package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.0.10", "1.0.9", true}, {"1.0.9", "1.0.10", false}, {"2.2.0.0", "2.2.0.0", false}, {"2.2.0.1", "2.2", true}, {"2.2", "2.2.0.0", false}, {"", "1.0", false}, {"1.0a", "0.9", false}} {
		if newer(c.a, c.b) != c.want {
			t.Errorf("newer(%q, %q) is not %v", c.a, c.b, c.want)
		}
	}
}

const sum = "d39354ff066b6d707d345a4266854973689ab240c084ffd15b28cd526c1a2174"

func entry(program, version, url, sum string, size int, notes string) string {
	return fmt.Sprintf(`{"format":1,"programs":{"%s":{"windows":{"version":"%s","url":"%s","sha256":"%s","size":%d,"notes":"%s"}}}}`, program, version, url, sum, size, notes)
}

func TestParse(t *testing.T) {
	good := entry("x", "2.2.0.1", downloads+"a.exe", sum, 5, "")
	if r, err := parse([]byte("\ufeff"+good), "x", downloads); err != nil || r == nil || r.Version != "2.2.0.1" {
		t.Errorf("good entry: %v %v", r, err)
	}
	if r, err := parse([]byte(good), "y", downloads); err != nil || r != nil {
		t.Errorf("entry of another program: %v %v", r, err)
	}
	for name, bad := range map[string]string{
		"foreign download": entry("x", "2.2.0.1", "https://example.com/a.exe", sum, 5, ""), "foreign notes": entry("x", "2.2.0.1", downloads+"a", sum, 5, "https://example.com"),
		"no sum": entry("x", "2.2.0.1", downloads+"a", "", 5, ""), "no size": entry("x", "2.2.0.1", downloads+"a", sum, 0, ""), "version": entry("x", "new", downloads+"a", sum, 5, ""), "no json": "<html>",
	} {
		if r, err := parse([]byte(bad), "x", downloads); err == nil {
			t.Errorf("%s was taken: %v", name, r)
		}
	}
}

func TestAddresses(t *testing.T) {
	for file, good := range map[string]bool{"https://fastvideo.ch/updates/a.json": true, "http://fastvideo.ch/a.json": false, "https://fastvideo.ch.example.com/a": false,
		"https://example.com/a.json": false, "http://127.0.0.1:8977/a.json": true, "http://127.0.0.1.example.com:80/a": false} {
		if _, err := newUpdater("x", "X", "1.0", "", file, "", &bytes.Buffer{}); (err == nil) != good {
			t.Errorf("%s: %v", file, err)
		}
	}
}

type lines struct {
	sync.Mutex
	bytes.Buffer
}

func (l *lines) Write(b []byte) (int, error) { l.Lock(); defer l.Unlock(); return l.Buffer.Write(b) }
func (l *lines) text() string                { l.Lock(); defer l.Unlock(); return l.Buffer.String() }

func TestUpdate(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	setup := bytes.Repeat([]byte("setup"), 100000)
	hash := sha256.Sum256(setup)
	good := hex.EncodeToString(hash[:])
	var file string
	online, slow := false, false
	mux := http.NewServeMux()
	web := httptest.NewServer(mux)
	defer web.Close()
	mux.HandleFunc("/v.json", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, file) })
	mux.HandleFunc("/setup.exe", func(w http.ResponseWriter, r *http.Request) {
		if !online {
			http.NotFound(w, r)
			return
		}
		w.Write(setup[:1000])
		w.(http.Flusher).Flush()
		if slow {
			<-r.Context().Done()
			return
		}
		w.Write(setup[1000:])
	})
	out := &lines{}
	config := filepath.Join(t.TempDir(), "new", "update.json")
	u, err := newUpdater("x", "X", "2.2.0.0", "", web.URL+"/v.json", config, out)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	u.question = func() { asked++ }

	file = entry("x", "2.2.0.0", web.URL+"/setup.exe", good, len(setup), "")
	if err := u.check(true); err != nil || u.state().Available || asked != 0 || !u.state().Checked {
		t.Fatalf("same version: %v %+v", err, u.state())
	}
	file = entry("x", "2.2.0.1", web.URL+"/setup.exe", good, len(setup), "")
	if err := u.check(true); err == nil || u.state().Available || asked != 0 {
		t.Fatal("a setup that is not online yet is no update")
	}
	online = true
	if err := u.check(false); err != nil || !u.state().Available || asked != 0 {
		t.Fatal("a later check finds it, but does not ask")
	}
	if u.check(true); asked != 1 {
		t.Fatal("the question comes at the start")
	}
	if err := u.setAsk(false); err != nil {
		t.Fatal(err)
	}
	if u.check(true); asked != 1 {
		t.Fatal("it can be switched off")
	}
	if again, _ := newUpdater("x", "X", "2.2.0.0", "", web.URL+"/v.json", config, out); again.ask {
		t.Error("the choice is not kept")
	}

	wait := func(what string, done func() bool) {
		t.Helper()
		for i := 0; i < 500; i++ {
			if done() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s: %+v", what, u.state())
	}
	started, left := "", make(chan bool, 1)
	start := func(path string) error {
		data, err := os.ReadFile(path)
		if !bytes.Equal(data, setup) || err != nil {
			t.Error("another file is started")
		}
		if os.Remove(path) == nil {
			t.Error("the checked file can be changed")
		}
		started = path
		return nil
	}
	refuse := func(string) error { return fmt.Errorf("refused") }
	u.install(refuse, nil)
	wait("refused", func() bool { return u.state().Phase == "" && u.state().Error == "refused" })

	slow = true
	u.install(start, nil)
	wait("loading", func() bool { s := u.state(); return s.Phase == "download" && u.loadedBytes() == 1000 })
	u.stopDownload()
	wait("cancelled", func() bool { s := u.state(); return s.Phase == "" && s.Error == "" })
	slow = false

	u.release.SHA256 = sum
	u.install(start, nil)
	wait("damaged", func() bool { return strings.Contains(u.state().Error, "not the published one") })
	if _, err := os.Stat(u.folder()); err == nil || started != "" {
		t.Error("a damaged setup stays or is started")
	}
	u.release.SHA256 = good
	u.install(start, func() { left <- true })
	<-left
	if filepath.Base(started) != "x-Setup-2.2.0.1.exe" || u.state().Phase != "leaving" || !strings.Contains(out.text(), `"phase":"leaving"`) {
		t.Errorf("started %q, %+v", started, u.state())
	}
}

func (u *updater) loadedBytes() int64 { u.mu.Lock(); defer u.mu.Unlock(); return u.loaded }

// A missing or unusable version file changes nothing: no question, no report, no log line.
func TestUnusableFile(t *testing.T) {
	var messages bytes.Buffer
	log.SetOutput(&messages)
	defer log.SetOutput(os.Stderr)
	status, file := 200, ""
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v.json" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		fmt.Fprint(w, file)
	}))
	defer web.Close()
	setup := web.URL + "/missing.exe"
	good := entry("x", "9.0", setup, sum, 5, "")
	for name, c := range map[string]struct {
		status int
		file   string
	}{
		"missing": {404, "not found"}, "server error": {500, good}, "empty": {200, ""}, "web page": {200, "<html></html>"}, "cut off": {200, good[:len(good)/2]},
		"null": {200, "null"}, "list": {200, "[]"}, "other program": {200, entry("y", "9.0", setup, sum, 5, "")}, "programs is text": {200, `{"programs":"x"}`},
		"version is a number": {200, `{"programs":{"x":{"windows":{"version":9}}}}`}, "no fields": {200, `{"programs":{"x":{"windows":{}}}}`}, "setup missing": {200, good},
	} {
		status, file = c.status, c.file
		out := &lines{}
		u, err := newUpdater("x", "X", "2.2.0.0", "", web.URL+"/v.json", filepath.Join(t.TempDir(), "update.json"), out)
		if err != nil {
			t.Fatal(err)
		}
		u.question = func() { t.Errorf("%s: asked", name) }
		u.check(true)
		if s := u.state(); s.Available || s.Error != "" || strings.Contains(out.text(), `"available":true`) || messages.Len() > 0 {
			t.Errorf("%s: %+v, %q, log %q", name, s, out.text(), messages.String())
		}
	}
}
