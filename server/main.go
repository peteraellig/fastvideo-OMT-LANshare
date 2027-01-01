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
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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

// "proxy" is a small picture for weak networks; it also asks an OMT sender for low quality.
var sizes = map[string]struct{ width, height int }{"proxy": {640, 360}, "720p": {1280, 720}, "1080p": {1920, 1080}, "UHD": {3840, 2160}}

// Normal bit rates in Mbit/s, per codec and picture size ("h264/1080p"); the setup page can change them.
var defaultRates = map[string]float64{
	"h264/proxy": 2, "h264/720p": 8, "h264/1080p": 10, "h264/UHD": 30,
	"h265/proxy": 1.5, "h265/720p": 6, "h265/1080p": 7, "h265/UHD": 25,
}

const (
	minRate = 0.2 // Mbit/s
	maxRate = 80  // the media process accepts up to 80 Mbit/s
)

// Bandwidth choice as a share of the normal bit rate, in percent.
var bandwidths = map[string]int{"low": 50, "normal": 100, "high": 175}

// Frame rate choice: the highest rate sent (0 = as the source); "30" halves 50 and 60 and keeps 25 and 30.
var frameRates = map[string]int{"source": 0, "30": 30}

const (
	defaultPort = 8895
	defaultName = "fastvideo"
)

type settings struct {
	Size      string             `json:"size"`
	Codec     string             `json:"codec"`
	Bandwidth string             `json:"bandwidth"`
	FPS       string             `json:"fps"`
	Rates     map[string]float64 `json:"rates"` // normal bit rates in Mbit/s, all keys of defaultRates
	Port      int                `json:"port"`  // HTTP (TCP) and media (UDP)
	Name      string             `json:"name"`  // <name>.local in the network
	Access    string             `json:"access"`     // shared access code, empty = open
	AccessKey string             `json:"access_key"` // signs the cookies, new with every code
}

// bitrate in bit/s that goes to each viewer.
func (s settings) bitrate() int {
	return int(min(maxRate, s.Rates[s.Codec+"/"+s.Size]*float64(bandwidths[s.Bandwidth])/100) * 1e6)
}

// bandwidthMbit is what each bandwidth choice sends with the current size and codec (for the labels).
func (s settings) bandwidthMbit() map[string]float64 {
	result := map[string]float64{}
	for choice := range bandwidths {
		other := s
		other.Bandwidth = choice
		result[choice] = float64(other.bitrate()) / 1e6
	}
	return result
}

// complete fills what an older settings file does not have.
func (s *settings) complete() {
	if s.FPS == "" {
		s.FPS = "source"
	}
	rates := map[string]float64{}
	for key, value := range defaultRates {
		rates[key] = value
		if saved, ok := s.Rates[key]; ok {
			rates[key] = saved
		}
	}
	s.Rates = rates
}

func (s settings) valid() bool {
	if _, ok := sizes[s.Size]; !ok || (s.Codec != "h264" && s.Codec != "h265") || bandwidths[s.Bandwidth] == 0 {
		return false
	}
	if _, ok := frameRates[s.FPS]; !ok || len(s.Rates) != len(defaultRates) {
		return false
	}
	for key, value := range s.Rates {
		if _, ok := defaultRates[key]; !ok || !(value >= minRate && value <= maxRate) {
			return false
		}
	}
	return (s.Port == 80 || s.Port >= 1024 && s.Port <= 65535) && validName.MatchString(s.Name) && validAccess(s.Access)
}

// encoding is what a running channel was started with; a change needs new channels.
func (s settings) encoding() string {
	return fmt.Sprintf("%s %s %d %s", s.Codec, s.Size, s.bitrate(), s.FPS)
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
	system   *systemSampler // load of the computer for the footer
	updates  *updates       // nil without the program window
	logins   loginLimit     // wrong access codes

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
	var request struct {
		SDP, Source, Audio string
		Proxy              bool // the device asks for the small picture (weak network)
	}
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
	wanted := current
	if request.Proxy {
		wanted = proxyOf(current)
	}
	c, err := s.channel(src, wanted)
	if err != nil {
		log.Printf("%s: %v", src.Name, err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	v, answer, err := connect(request.SDP, wanted.Codec, mux, 2*wanted.bitrate(), choice, c, s.close)
	if err != nil {
		log.Printf("Connection failed: %v", err)
		s.release(c)
		http.Error(w, "Connection failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	v.remote, _, _ = net.SplitHostPort(r.RemoteAddr)
	s.mu.Lock()
	added := reflect.DeepEqual(s.settings, current) && c.add(v)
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
	if request.Proxy {
		log.Printf("Viewer %s: %s (proxy)", v.remote, src.Name)
	} else {
		log.Printf("Viewer %s: %s", v.remote, src.Name)
	}
	writeJSON(w, map[string]string{"session": v.id, "sdp": answer, "type": "answer"})
}

// channel returns the running encoding of this source with these settings, or starts it. A source can run
// twice at the same time (full picture and proxy); viewers with the same choice share one.
func (s *server) channel(src source, current settings) (*channel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := src.ID + "|" + current.encoding()
	if c := s.channels[key]; c != nil {
		return c, nil
	}
	address := src.Name
	if src.Kind == "ndi" {
		address = "ndi://" + src.Name
	}
	c, err := startChannel(s.media, key, src.Name, address, current, s.forget)
	if err != nil {
		return nil, err
	}
	s.channels[key] = c
	return c, nil
}

// proxyOf is what a viewer gets who chose "Proxy" on the device: small picture, at most 25/30 pictures.
func proxyOf(current settings) settings {
	current.Size, current.FPS = "proxy", "30"
	return current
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
	if reflect.DeepEqual(old, next) {
		return nil
	}
	newCode := old.Access != next.Access
	if newCode {
		next.AccessKey = newAccessKey()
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
	if newCode {
		s.logins.reset()
		if next.Access == "" {
			log.Print("Access code removed: open to the local network")
		} else {
			log.Print("New access code: every device has to enter it")
		}
	}
	if old.encoding() != next.encoding() || old.Port != next.Port || newCode && next.Access != "" {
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

// onThisPC: the request comes from the computer the program runs on, over localhost.
func onThisPC(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	return err == nil && ip != nil && ip.IsLoopback()
}

// overview is the status for the setup page (this PC only, see guard).
func (s *server) overview() map[string]any {
	s.mu.Lock()
	current := s.settings
	s.mu.Unlock()
	open := firewallOpen(current.Port) // asks Windows, outside the lock
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]any{"version": version, "size": s.settings.Size, "codec": s.settings.Codec, "bandwidth": s.settings.Bandwidth,
		"fps": s.settings.FPS, "rates": s.settings.Rates, "bandwidthMbit": s.settings.bandwidthMbit(), "defaultRates": defaultRates, "minRate": minRate, "maxRate": maxRate,
		"mbit": float64(s.settings.bitrate()) / 1e6, "port": s.settings.Port,
		"name": s.settings.Name, "firewall": open, "addresses": addresses(s.settings), "active": s.active(), "system": s.system.stats(), "access": s.settings.Access, "update": s.updates.newer()}
}

// active lists the sources being watched; the caller holds s.mu.
func (s *server) active() []map[string]any {
	active := []map[string]any{}
	for _, c := range s.channels {
		c.mu.Lock()
		viewers := len(c.viewers)
		c.mu.Unlock()
		st := c.status()
		active = append(active, map[string]any{"name": c.name, "viewers": viewers, "size": st.Size, "fps": st.FPS, "input": st.Input, "proxy": c.proxy})
	}
	sort.Slice(active, func(i, j int) bool { // by name, the full picture before the proxy
		a, b := active[i]["name"].(string), active[j]["name"].(string)
		return a < b || a == b && !active[i]["proxy"].(bool)
	})
	return active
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
	m.HandleFunc("POST /api/login", s.login)
	m.HandleFunc("POST /api/setup", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		current := s.settings
		s.mu.Unlock()
		// The request changes only what it contains; the rest stays as it is.
		next := current
		next.Rates = maps.Clone(current.Rates)
		// JSON only, so that a foreign web page cannot post a form here.
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") ||
			json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&next) != nil || !next.valid() {
			http.Error(w, fmt.Sprintf("Invalid setting: port 80 or 1024-65535; name from a-z, 0-9 and -; bit rates %g to %g Mbit/s; access code empty or 4 to 32 characters", minRate, float64(maxRate)), http.StatusBadRequest)
			return
		}
		next.AccessKey = current.AccessKey
		if err := s.apply(next); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, s.overview())
	})
	m.HandleFunc("POST /api/update", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") { // not by a foreign page's form
			http.Error(w, "Invalid request", http.StatusBadRequest)
			return
		}
		s.updates.show()
		writeJSON(w, struct{}{})
	})
	m.HandleFunc("POST /api/firewall", func(w http.ResponseWriter, r *http.Request) {
		// Raises the Windows administrator prompt, so not by a foreign page's form.
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "Invalid request", http.StatusBadRequest)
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
	guarded := s.guard(m)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		guarded.ServeHTTP(w, r)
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
	s.complete()
	if data, err := os.ReadFile(file); err == nil {
		saved := s
		saved.Rates = nil
		if json.Unmarshal(data, &saved) == nil {
			saved.complete()
			if saved.valid() {
				s = saved
			}
		}
	}
	return s
}

// startLog opens the log file. It stays open until the process ends: a failed start is written after run has returned.
func startLog(file string) (*os.File, error) {
	logFile, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	log.SetOutput(io.MultiWriter(logFile, os.Stderr)) // the file first: there is no console
	return logFile, nil
}

func run(port int, open, child bool) error {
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
	if _, err = startLog(filepath.Join(data, "server.log")); err != nil {
		return err
	}
	var news *updates
	if open {
		news = startUpdates(exe, data, closeProgram)
	}
	job, err := killChildrenOnExit()
	if err != nil {
		log.Printf("Media processes are not tied to this program: %v", err)
		job = 0
	}
	settingsFile := filepath.Join(data, "settings.json")
	s := &server{media: media, settingsFile: settingsFile, settings: loadSettings(settingsFile),
		channels: map[string]*channel{}, viewers: map[string]*viewer{}, system: startSystemSampler(job), updates: news}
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
	log.Printf("FastVideo OMT LANshare %s, %s %s, %.1f Mbit/s, frame rate %s", version, s.settings.Size, codecName(s.settings.Codec),
		float64(s.settings.bitrate())/1e6, s.settings.FPS)
	s.announce(s.settings)
	switch {
	case child:
		go s.report(os.Stdout)
		waitForStop(os.Stdin)
	case open:
		showProgram(s.settings.Port, data)
	default:
		select {} // until the process is ended
	}
	log.Print("Stopped.")
	return nil
}

func main() {
	port := flag.Int("port", 0, "HTTP (TCP) and media (UDP) port instead of the saved one")
	noWindow := flag.Bool("no-browser", false, "run without the program window")
	child := flag.Bool("child", false, "run as part of another program: no window, state on stdout, ends with stdin")
	flag.Parse()
	window := !*noWindow && !*child
	if window && alreadyOpen() {
		return
	}
	if err := run(*port, window, *child); err != nil {
		log.Print(err)
		if window {
			messageBox(err.Error())
		}
		os.Exit(1)
	}
}
