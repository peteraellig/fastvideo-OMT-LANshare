// fastvideo-update: the update note as a small program of its own, for any program in any language.
// A newer version is announced by a small file on fastvideo.ch; the setup itself is on GitHub. This program looks shortly after its
// start and then once a day, in the background; without internet or without a usable file nothing happens. If there is something newer it asks in a window of its
// own, once per start, and can be told not to. Nothing is loaded or installed without a click. See README.md for the use in a program.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	site      = "https://fastvideo.ch/"
	downloads = "https://github.com/peteraellig/" // a setup from anywhere else is not taken
	maxSize   = 1 << 30
)

var (
	errDamaged    = errors.New("the downloaded setup is not the published one, it was deleted")
	versionFormat = regexp.MustCompile(`^\d{1,5}(\.\d{1,5}){1,4}$`)
	programFormat = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	testAddress   = regexp.MustCompile(`^http://127\.0\.0\.1:\d+/`)
)

// release is one entry of the file: programs -> name of the program -> windows.
type release struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Notes   string `json:"notes"` // page with the changes
}

type updater struct {
	program, name, current, note string
	file, downloads              string
	config                       string // update.json with the choice "ask at the start"
	elevated                     bool   // the setup asks for administrator rights (not in a test on this PC)
	out                          io.Writer
	client                       *http.Client
	question                     func() // opens the window

	mu      sync.Mutex
	ask     bool
	checked bool
	release *release
	phase   string // "", "download", "confirm" (Windows asks), "leaving"
	loaded  int64
	err     string
	cancel  context.CancelFunc
	sent    string
}

// state is for the window and, as "Update={json}", for the program this one belongs to.
type state struct {
	Name      string `json:"name"`
	Current   string `json:"current"`
	Checked   bool   `json:"checked"`
	Available bool   `json:"available"`
	Version   string `json:"version"`
	Size      int64  `json:"size"`
	Notes     bool   `json:"notes"`
	Note      string `json:"note"`
	Ask       bool   `json:"ask"`
	Phase     string `json:"phase"`
	Percent   int    `json:"percent"`
	Error     string `json:"error"`
}

// newer: is version a higher than b? Numbers are compared, not letters: 1.0.10 is newer than 1.0.9.
func newer(a, b string) bool {
	if !versionFormat.MatchString(a) || !versionFormat.MatchString(b) {
		return false
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(x), len(y)); i++ {
		var n, m int
		if i < len(x) {
			n, _ = strconv.Atoi(x[i])
		}
		if i < len(y) {
			m, _ = strconv.Atoi(y[i])
		}
		if n != m {
			return n > m
		}
	}
	return false
}

// parse takes the entry of this program out of the file (nil = none). An entry that is not complete counts as an error.
func parse(data []byte, program, downloads string) (*release, error) {
	var file struct {
		Programs map[string]map[string]release `json:"programs"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(data), "\ufeff")), &file); err != nil {
		return nil, err
	}
	r, ok := file.Programs[program]["windows"]
	if !ok {
		return nil, nil
	}
	sum, err := hex.DecodeString(r.SHA256)
	if !versionFormat.MatchString(r.Version) || err != nil || len(sum) != sha256.Size || r.Size < 1 || r.Size > maxSize ||
		!strings.HasPrefix(r.URL, downloads) || r.Notes != "" && !strings.HasPrefix(r.Notes, downloads) {
		return nil, errors.New("the entry of this program is not valid")
	}
	r.SHA256 = strings.ToLower(r.SHA256)
	return &r, nil
}

func newUpdater(program, name, current, note, file, config string, out io.Writer) (*updater, error) {
	u := &updater{program: program, name: name, current: current, note: note, file: file, downloads: downloads, config: config, elevated: true, out: out, ask: true}
	if test := testAddress.FindString(file); test != "" { // a web server on this PC, for tests
		u.downloads, u.elevated = test, false
	} else if !strings.HasPrefix(file, site) {
		return nil, fmt.Errorf("-file has to be an address on %s", site)
	}
	if !programFormat.MatchString(program) || !versionFormat.MatchString(current) || name == "" {
		return nil, errors.New("-program, -name and -version are needed")
	}
	if u.config == "" {
		u.config = filepath.Join(os.Getenv("LOCALAPPDATA"), "fastvideo-update", program+".json")
	}
	u.client = &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.Scheme != "https" && via[0].URL.Scheme == "https" {
			return errors.New("redirect not followed")
		}
		return nil
	}}
	if data, err := os.ReadFile(u.config); err == nil {
		saved := struct {
			Ask bool `json:"ask"`
		}{true}
		if err := json.Unmarshal(data, &saved); err != nil {
			log.Printf("%s cannot be read: %v", filepath.Base(u.config), err)
		} else {
			u.ask = saved.Ask
		}
	}
	return u, nil
}

func (u *updater) folder() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "fastvideo-update", u.program)
}

func (u *updater) state() state {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.stateLocked()
}

func (u *updater) stateLocked() state {
	s := state{Name: u.name, Current: u.current, Checked: u.checked, Note: u.note, Ask: u.ask, Phase: u.phase, Error: u.err}
	if r := u.release; r != nil {
		s.Available, s.Version, s.Size, s.Notes = true, r.Version, r.Size, r.Notes != ""
		s.Percent = int(u.loaded * 100 / r.Size)
	}
	return s
}

// report tells the other program what changed; the caller holds u.mu.
func (u *updater) report() {
	data, _ := json.Marshal(u.stateLocked())
	if line := string(data); line != u.sent {
		u.sent = line
		fmt.Fprintf(u.out, "Update=%s\n", line)
	}
}

func (u *updater) watch() {
	os.RemoveAll(u.folder()) // the setup of the last update
	time.Sleep(4 * time.Second)
	for first := true; ; first = false {
		wait := 24 * time.Hour
		if u.check(first) != nil { // no file, or one that cannot be used: nothing happens, not even a line in the log
			wait = time.Hour
		}
		time.Sleep(wait)
	}
}

func (u *updater) get(ctx context.Context, method, url string) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "fastvideo-update")
	r.Header.Set("Cache-Control", "no-cache")
	res, err := u.client.Do(r)
	if err == nil && res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s: %s", r.URL.Host, res.Status)
	}
	return res, err
}

// check reads the file. atStart: only then the question may come by itself.
func (u *updater) check(atStart bool) error {
	ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	res, err := u.get(ctx, "GET", u.file)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	res.Body.Close()
	if err != nil {
		return err
	}
	r, err := parse(data, u.program, u.downloads)
	if err != nil {
		return err
	}
	if r != nil && !newer(r.Version, u.current) {
		r = nil
	}
	if r != nil { // the file may be online before the setup is: then it is no update yet
		if res, err = u.get(ctx, "HEAD", r.URL); err != nil {
			return fmt.Errorf("version %s is announced but cannot be loaded: %w", r.Version, err)
		}
		res.Body.Close()
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.checked = true
	if u.phase != "" {
		return nil // an update is running with the entry read before
	}
	if r != nil && (u.release == nil || u.release.Version != r.Version) {
		log.Printf("version %s is available", r.Version)
	}
	u.release = r
	u.report()
	if atStart && r != nil && u.ask && u.question != nil {
		u.question()
	}
	return nil
}

func (u *updater) setAsk(ask bool) error {
	data, _ := json.Marshal(map[string]bool{"ask": ask})
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(u.config), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(u.config+".tmp", append(data, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(u.config+".tmp", u.config); err != nil {
		return err
	}
	u.ask = ask
	u.report()
	return nil
}

// install loads the setup, checks it and hands it to start. Until Windows has been told yes, everything goes on running.
func (u *updater) install(start func(path string) error, leave func()) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.phase != "" || u.release == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.phase, u.loaded, u.err, u.cancel = "download", 0, "", cancel
	u.report()
	r := *u.release
	go func() {
		defer cancel()
		err := u.run(ctx, r, start)
		u.mu.Lock()
		if err == nil {
			log.Printf("the setup of version %s is running", r.Version)
			u.phase = "leaving"
			u.report()
			u.mu.Unlock()
			leave()
			return
		}
		u.phase, u.loaded, u.err = "", 0, err.Error()
		if ctx.Err() != nil {
			u.err = "" // stopped by hand
		}
		u.report()
		u.mu.Unlock()
		log.Printf("update not installed: %v", err)
		os.RemoveAll(u.folder())
	}()
}

func (u *updater) stopDownload() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.phase == "download" {
		u.cancel()
	}
}

func (u *updater) run(ctx context.Context, r release, start func(path string) error) error {
	log.Printf("loading %s", r.URL)
	path, err := u.load(ctx, r)
	if err != nil {
		return err
	}
	// The file is checked while nobody can change it, and stays so until the setup is started.
	file, err := lockedOpen(path)
	if err != nil {
		return err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return err
	}
	if hex.EncodeToString(sum.Sum(nil)) != r.SHA256 {
		return errDamaged
	}
	u.mu.Lock()
	if ctx.Err() != nil {
		u.mu.Unlock()
		return ctx.Err()
	}
	u.phase = "confirm"
	u.report()
	u.mu.Unlock()
	return start(path)
}

func (u *updater) load(ctx context.Context, r release) (string, error) {
	dir := u.folder()
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, u.program+"-Setup-"+r.Version+".exe")
	res, err := u.get(ctx, "GET", r.URL)
	if err != nil {
		return "", fmt.Errorf("the setup could not be loaded: %w", err)
	}
	defer res.Body.Close()
	file, err := os.Create(path)
	if err != nil {
		return "", err
	}
	// A download that stands still for a minute is given up.
	still := time.AfterFunc(time.Minute, func() { res.Body.Close() })
	defer still.Stop()
	n, err := io.Copy(file, io.LimitReader(readerFunc(func(b []byte) (int, error) {
		n, err := res.Body.Read(b)
		if n > 0 {
			still.Reset(time.Minute)
			u.mu.Lock()
			u.loaded = min(u.loaded+int64(n), r.Size)
			u.report()
			u.mu.Unlock()
		}
		return n, err
	}), r.Size+1))
	if closed := file.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return "", fmt.Errorf("the setup could not be loaded: %w", err)
	}
	if n != r.Size {
		return "", errDamaged
	}
	return path, nil
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }

func main() {
	program := flag.String("program", "", "name of the program in the version file, for example io-sdi-omt")
	name := flag.String("name", "", "visible name of the program")
	current := flag.String("version", "", "version that is running")
	file := flag.String("file", "", "address of the version file on "+site)
	config := flag.String("config", "", "file that keeps the choice whether to ask at the start")
	note := flag.String("note", "", "what the installation interrupts, shown in the question")
	icon := flag.String("icon", "", "program file whose icon the window shows")
	pid := flag.Int("pid", 0, "process id of a program that does not talk to this one: it is watched, and closed when the setup runs")
	flag.Parse()
	log.SetFlags(0)
	u, err := newUpdater(*program, *name, *current, *note, *file, *config, os.Stdout)
	if err != nil {
		log.Print(err)
		os.Exit(2)
	}
	show := make(chan struct{}, 1)
	ask := func() {
		select {
		case show <- struct{}{}:
		default:
		}
	}
	u.question = ask
	if *pid != 0 {
		go func() { waitForProcess(*pid); os.Exit(0) }()
	} else {
		go func() { // the other program: "show" opens the window, "stop" or its end is the end here
			lines := bufio.NewScanner(os.Stdin)
			for lines.Scan() {
				switch lines.Text() {
				case "show":
					ask()
				case "stop":
					os.Exit(0)
				}
			}
			os.Exit(0)
		}()
	}
	go u.watch()
	for range show { // the window belongs to the main thread
		if u.state().Available {
			openWindow(u, *icon, *pid, show)
		}
	}
}
