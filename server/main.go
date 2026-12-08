// FastVideo OMT LANshare (FastVideo Browser2): share OMT and NDI sources in a browser (iPad) over WebRTC.
// Web server, source list and the channels shared by the viewers. Media work happens in fvb-media.exe.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
)

var version = "dev"

//go:embed web
var web embed.FS

const (
	maxViewers  = 20
	idleTimeout = 15 * time.Second // the page asks for the status every 2 s
)

var sizes = map[string]struct{ width, height int }{"720p": {1280, 720}, "1080p": {1920, 1080}, "UHD": {3840, 2160}}

var bitrates = map[string]map[string]int{
	"h264": {"720p": 8_000_000, "1080p": 14_000_000, "UHD": 40_000_000},
	"h265": {"720p": 6_000_000, "1080p": 10_000_000, "UHD": 28_000_000},
}

// Bandwidth choice as a share of the normal bit rate, in percent (the media process accepts up to 80 Mbit/s).
var bandwidths = map[string]int{"low": 50, "normal": 100, "high": 175}

func bitrate(codec, size, bandwidth string) int { return bitrates[codec][size] / 100 * bandwidths[bandwidth] }

const (
	defaultPort = 8895
	defaultName = "fastvideo"
)

type settings struct {
	Size      string `json:"size"`
	Codec     string `json:"codec"`
	Bandwidth string `json:"bandwidth"`
	Port      int    `json:"port"` // HTTP (TCP) and media (UDP)
	Name      string `json:"name"` // <name>.local in the network
}

func (s settings) valid() bool {
	return bitrates[s.Codec][s.Size] > 0 && bandwidths[s.Bandwidth] > 0 && (s.Port == 80 || s.Port >= 1024 && s.Port <= 65535) && validName.MatchString(s.Name)
}

type source struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type server struct {
	media        string // fvb-media.exe
	settingsFile string
	setupMu      sync.Mutex // one settings change at a time

	mu       sync.Mutex
	mux      *ice.MultiUDPMuxDefault // media on the same port number as the web page
	web      *http.Server
	mdns     io.Closer // answers for the own name
	settings settings
	channels map[string]*channel
	viewers  map[string]*viewer

	listMu  sync.Mutex
	sources []source
	errors  map[string]string
	listed  time.Time
}

// discover asks fvb-media for the OMT and NDI sources (both at once).
func (s *server) discover() ([]source, map[string]string) {
	s.listMu.Lock()
	defer s.listMu.Unlock()
	if time.Since(s.listed) < 2*time.Second {
		return s.sources, s.errors
	}
	kinds := []string{"omt", "ndi"}
	found := make([][]string, len(kinds))
	failed := make([]string, len(kinds))
	var wait sync.WaitGroup
	for i, kind := range kinds {
		wait.Add(1)
		go func() {
			defer wait.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, s.media, "--list-"+kind)
			hidden(cmd)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				failed[i] = err.Error()
				if _, message, ok := strings.Cut(stderr.String(), "MEDIA_ERROR "); ok {
					failed[i] = strings.TrimSpace(message)
				}
				return
			}
			for _, line := range strings.Split(string(out), "\n") {
				if line = strings.TrimSpace(line); line != "" {
					found[i] = append(found[i], line)
				}
			}
		}()
	}
	wait.Wait()
	sources, problems := []source{}, map[string]string{}
	for i, kind := range kinds {
		sort.Strings(found[i])
		for _, name := range found[i] {
			sources = append(sources, source{ID: kind + "|" + name, Kind: kind, Name: name})
		}
		if failed[i] != "" {
			problems[kind] = failed[i]
		}
	}
	s.sources, s.errors, s.listed = sources, problems, time.Now()
	return sources, problems
}

func (s *server) find(id string) (source, bool) {
	s.listMu.Lock()
	for _, src := range s.sources {
		if src.ID == id {
			s.listMu.Unlock()
			return src, true
		}
	}
	s.listMu.Unlock()
	sources, _ := s.discover() // the server was restarted: the page knows more than we do
	for _, src := range sources {
		if src.ID == id {
			return src, true
		}
	}
	return source{}, false
}

// offer connects one browser to a source.
func (s *server) offer(w http.ResponseWriter, r *http.Request) {
	var request struct{ SDP, Source, Audio string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&request); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}
	choice, err := parseSelection(request.Audio)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	src, ok := s.find(request.Source)
	if !ok {
		http.Error(w, "Source is not available", http.StatusNotFound)
		return
	}
	s.mu.Lock()
	current, count, mux := s.settings, len(s.viewers), s.mux
	s.mu.Unlock()
	if count >= maxViewers {
		http.Error(w, "Too many viewers", http.StatusServiceUnavailable)
		return
	}
	if !supportsCodec(request.SDP, current.Codec) {
		http.Error(w, "This browser cannot receive "+codecName(current.Codec), http.StatusBadRequest)
		return
	}
	c, err := s.channel(src, current)
	if err != nil {
		log.Printf("%s: %v", src.Name, err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	v, answer, err := connect(request.SDP, current.Codec, mux, 2*bitrate(current.Codec, current.Size, current.Bandwidth), choice, c, s.close)
	if err != nil {
		log.Printf("Connection failed: %v", err)
		s.release(c)
		http.Error(w, "Connection failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	v.remote, _, _ = net.SplitHostPort(r.RemoteAddr)
	s.mu.Lock()
	added := s.settings == current && c.add(v)
	if added {
		s.viewers[v.id] = v
	}
	s.mu.Unlock()
	if !added {
		v.close()
		s.release(c)
		http.Error(w, "The source or the settings changed, please try again", http.StatusServiceUnavailable)
		return
	}
	log.Printf("Viewer %s: %s", v.remote, src.Name)
	writeJSON(w, map[string]string{"session": v.id, "sdp": answer, "type": "answer"})
}

func (s *server) channel(src source, current settings) (*channel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.channels[src.ID]; c != nil && c.codec == current.Codec && c.size == current.Size && c.bandwidth == current.Bandwidth {
		return c, nil
	}
	address := src.Name
	if src.Kind == "ndi" {
		address = "ndi://" + src.Name
	}
	c, err := startChannel(s.media, src.ID, src.Name, address, current.Codec, current.Size, current.Bandwidth, s.forget)
	if err != nil {
		return nil, err
	}
	s.channels[src.ID] = c
	return c, nil
}

// forget drops a channel whose media process has ended; its viewers see the error and reconnect.
func (s *server) forget(c *channel) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.channels[c.id] == c {
		delete(s.channels, c.id)
	}
}

// release stops a channel nobody watches.
func (s *server) release(c *channel) {
	s.mu.Lock()
	c.mu.Lock()
	unused := len(c.viewers) == 0
	c.mu.Unlock()
	if unused && s.channels[c.id] == c {
		delete(s.channels, c.id)
	}
	s.mu.Unlock()
	if unused {
		go c.stop()
	}
}

func (s *server) close(v *viewer) {
	s.mu.Lock()
	_, known := s.viewers[v.id]
	delete(s.viewers, v.id)
	s.mu.Unlock()
	v.close()
	if known && v.channel.remove(v) == 0 {
		s.release(v.channel)
	}
}

func (s *server) viewer(w http.ResponseWriter, r *http.Request) *viewer {
	s.mu.Lock()
	v := s.viewers[r.PathValue("id")]
	s.mu.Unlock()
	if v == nil {
		http.Error(w, "Session ended", http.StatusNotFound)
		return nil
	}
	v.touch()
	return v
}

func (s *server) all() []*viewer {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]*viewer, 0, len(s.viewers))
	for _, v := range s.viewers {
		list = append(list, v)
	}
	return list
}

func (s *server) reap() {
	for range time.Tick(3 * time.Second) {
		for _, v := range s.all() {
			if time.Since(time.Unix(0, v.seen.Load())) > idleTimeout {
				s.close(v)
			}
		}
	}
}

// listen opens the web page and the media port; the running ones are replaced only if that works.
func (s *server) listen(port int) error {
	listener, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return fmt.Errorf("port %d is in use (already running?): %w", port, err)
	}
	mux, err := ice.NewMultiUDPMuxFromPort(port, ice.UDPMuxFromPortWithNetworks(ice.NetworkTypeUDP4))
	if err != nil {
		listener.Close()
		return fmt.Errorf("UDP port %d is in use: %w", port, err)
	}
	web := &http.Server{Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second}
	s.mu.Lock()
	oldWeb, oldMux := s.web, s.mux
	s.web, s.mux = web, mux
	s.mu.Unlock()
	go func() {
		if err := web.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	if oldWeb != nil {
		go func() { // after the request that asked for the change has been answered
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			oldWeb.Shutdown(ctx)
			oldMux.Close()
		}()
	}
	return nil
}

// apply changes picture size, codec or port: every viewer reconnects by itself.
func (s *server) apply(next settings) error {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	s.mu.Lock()
	old := s.settings
	s.mu.Unlock()
	if old == next {
		return nil
	}
	if old.Port != next.Port {
		if err := s.listen(next.Port); err != nil {
			return err
		}
		log.Printf("Now on port %d. The firewall has to allow it.", next.Port)
	}
	if old.Name != next.Name {
		s.rename(next.Name)
	}
	if old.Port != next.Port || old.Name != next.Name {
		s.announce(next)
	}
	s.mu.Lock()
	s.settings = next
	s.mu.Unlock()
	if old.Size != next.Size || old.Codec != next.Codec || old.Bandwidth != next.Bandwidth || old.Port != next.Port {
		for _, v := range s.all() {
			s.close(v)
		}
	}
	data, _ := json.MarshalIndent(next, "", "  ")
	if err := os.WriteFile(s.settingsFile, data, 0o644); err != nil {
		return fmt.Errorf("setting is active but could not be saved: %w", err)
	}
	return nil
}

// rename replaces the name this program answers to; without it the other addresses still work.
func (s *server) rename(name string) {
	s.mu.Lock()
	old := s.mdns
	s.mdns = nil
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	conn, err := advertise(name)
	if err != nil {
		log.Printf("The name %s.local cannot be announced: %v", name, err)
		return
	}
	s.mu.Lock()
	s.mdns = conn
	s.mu.Unlock()
}

func (s *server) announce(current settings) {
	for _, url := range addresses(current) {
		log.Printf("On the iPad open  %s", url)
	}
	log.Printf("Setup on this PC:  http://localhost:%d/setup", current.Port)
}

// addresses: by the own name and the computer name first (they stay when the IP changes), then by IP.
func addresses(current settings) []string {
	hosts := []string{current.Name + ".local"}
	if computer, err := os.Hostname(); err == nil {
		hosts = append(hosts, strings.ToLower(computer)+".local")
	}
	hosts = append(hosts, localAddresses()...)
	suffix := ""
	if current.Port != 80 {
		suffix = fmt.Sprintf(":%d", current.Port)
	}
	for i, host := range hosts {
		hosts[i] = "http://" + host + suffix + "/"
	}
	return hosts
}

// onThisPC: the request comes from the computer the program runs on.
func onThisPC(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return slices.Contains(localAddresses(), host)
}

func (s *server) overview() map[string]any {
	s.mu.Lock()
	current := s.settings
	s.mu.Unlock()
	open := firewallOpen(current.Port) // asks Windows, outside the lock
	s.mu.Lock()
	defer s.mu.Unlock()
	active := []map[string]any{}
	for _, c := range s.channels {
		c.mu.Lock()
		viewers := len(c.viewers)
		c.mu.Unlock()
		st := c.status()
		active = append(active, map[string]any{"name": c.name, "viewers": viewers, "size": st.Size, "fps": st.FPS, "input": st.Input})
	}
	sort.Slice(active, func(i, j int) bool { return active[i]["name"].(string) < active[j]["name"].(string) })
	return map[string]any{"version": version, "size": s.settings.Size, "codec": s.settings.Codec, "bandwidth": s.settings.Bandwidth,
		"mbit": float64(bitrate(s.settings.Codec, s.settings.Size, s.settings.Bandwidth)) / 1e6, "port": s.settings.Port,
		"name": s.settings.Name, "firewall": open, "addresses": addresses(s.settings), "active": active}
}

func (s *server) routes() http.Handler {
	files, _ := fs.Sub(web, "web")
	page := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, name) }
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", page("index.html"))
	m.HandleFunc("GET /setup", page("setup.html"))
	m.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(files)))
	m.HandleFunc("GET /api/sources", func(w http.ResponseWriter, r *http.Request) {
		sources, problems := s.discover()
		writeJSON(w, map[string]any{"version": version, "sources": sources, "errors": problems})
	})
	m.HandleFunc("POST /api/offer", s.offer)
	m.HandleFunc("GET /api/session/{id}", func(w http.ResponseWriter, r *http.Request) {
		if v := s.viewer(w, r); v != nil {
			writeJSON(w, v.channel.status())
		}
	})
	m.HandleFunc("POST /api/session/{id}/audio", func(w http.ResponseWriter, r *http.Request) {
		v := s.viewer(w, r)
		if v == nil {
			return
		}
		var request struct{ Audio string }
		err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&request)
		choice, bad := parseSelection(request.Audio)
		if err != nil || bad != nil {
			http.Error(w, "unknown audio selection", http.StatusBadRequest)
			return
		}
		v.choice.Store(choice)
		writeJSON(w, struct{}{})
	})
	m.HandleFunc("DELETE /api/session/{id}", func(w http.ResponseWriter, r *http.Request) {
		if v := s.viewer(w, r); v != nil {
			s.close(v)
			writeJSON(w, struct{}{})
		}
	})
	m.HandleFunc("GET /api/setup", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.overview()) })
	m.HandleFunc("POST /api/setup", func(w http.ResponseWriter, r *http.Request) {
		var next settings
		// JSON only, so that a foreign web page cannot post a form here.
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") ||
			json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&next) != nil || !next.valid() {
			http.Error(w, "Invalid setting: port 80 or 1024-65535; name from a-z, 0-9 and -", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		current := s.settings
		s.mu.Unlock()
		if (next.Port != current.Port || next.Name != current.Name) && !onThisPC(r) {
			http.Error(w, "Name and port can only be changed on the PC itself", http.StatusForbidden)
			return
		}
		if err := s.apply(next); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, s.overview())
	})
	m.HandleFunc("POST /api/firewall", func(w http.ResponseWriter, r *http.Request) {
		// Raises the Windows administrator prompt, so only on the PC itself (and not by a foreign page's form).
		if !onThisPC(r) || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "The firewall can only be opened on the PC itself", http.StatusForbidden)
			return
		}
		s.mu.Lock()
		port := s.settings.Port
		s.mu.Unlock()
		if err := openFirewall(port); err != nil {
			http.Error(w, "Not started: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, struct{}{})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		m.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}

func codecName(codec string) string {
	if codec == "h265" {
		return "H.265"
	}
	return "H.264"
}

func localAddresses() []string {
	list := []string{}
	addresses, _ := net.InterfaceAddrs()
	for _, a := range addresses {
		if n, ok := a.(*net.IPNet); ok {
			if ip := n.IP.To4(); ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
				list = append(list, ip.String())
			}
		}
	}
	return list
}

func loadSettings(file string) settings {
	s := settings{Size: "1080p", Codec: "h264", Bandwidth: "normal", Port: defaultPort, Name: defaultName}
	if data, err := os.ReadFile(file); err == nil {
		saved := s
		if json.Unmarshal(data, &saved) == nil && saved.valid() {
			s = saved
		}
	}
	return s
}

func run(port int, open bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	media := filepath.Join(filepath.Dir(exe), "fvb-media.exe")
	if _, err = os.Stat(media); err != nil {
		return fmt.Errorf("fvb-media.exe is missing: %w", err)
	}
	data := filepath.Join(os.Getenv("LOCALAPPDATA"), "FastVideoBrowser2")
	if err = os.MkdirAll(data, 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(filepath.Join(data, "server.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer logFile.Close()
	log.SetOutput(io.MultiWriter(logFile, os.Stderr)) // the file first: there is no console
	if err = killChildrenOnExit(); err != nil {
		log.Printf("Media processes are not tied to this program: %v", err)
	}
	settingsFile := filepath.Join(data, "settings.json")
	s := &server{media: media, settingsFile: settingsFile, settings: loadSettings(settingsFile),
		channels: map[string]*channel{}, viewers: map[string]*viewer{}}
	if port != 0 {
		s.settings.Port = port
	}
	if !s.settings.valid() {
		return errors.New("port must be 80 or between 1024 and 65535")
	}
	if err = s.listen(s.settings.Port); err != nil {
		return err
	}
	s.rename(s.settings.Name)
	go s.reap()
	log.Printf("FastVideo OMT LANshare %s, %s %s, bandwidth %s", version, s.settings.Size, codecName(s.settings.Codec), s.settings.Bandwidth)
	s.announce(s.settings)
	if !open {
		select {} // until the process is ended
	}
	showProgram(s.settings.Port, data)
	log.Print("Stopped.")
	return nil
}

func main() {
	port := flag.Int("port", 0, "HTTP (TCP) and media (UDP) port instead of the saved one")
	noWindow := flag.Bool("no-browser", false, "run without the program window")
	flag.Parse()
	if !*noWindow && alreadyOpen() {
		return
	}
	if err := run(*port, !*noWindow); err != nil {
		log.Print(err)
		if !*noWindow {
			messageBox(err.Error())
		}
		os.Exit(1)
	}
}
