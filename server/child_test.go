package main

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaitForStop(t *testing.T) {
	for name, input := range map[string]string{"stop": "hello\nstop\nmore\n", "other program gone": "", "Windows line end": "stop\r\n"} {
		done := make(chan struct{})
		go func() { waitForStop(strings.NewReader(input)); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Errorf("%s: did not return", name)
		}
	}
	reader, writer := io.Pipe()
	done := make(chan struct{})
	go func() { waitForStop(reader); close(done) }()
	io.WriteString(writer, "something else\n")
	select {
	case <-done:
		t.Error("another line must not stop it")
	case <-time.After(100 * time.Millisecond):
	}
	writer.Close()
	<-done
}

func TestChildState(t *testing.T) {
	s := &server{settings: loadSettings(""), channels: map[string]*channel{}, viewers: map[string]*viewer{}}
	s.settings.Access = "secret"
	data, port := s.childState(true)
	var state struct {
		Port, Viewers    int
		Addresses        []string
		Firewall, Access bool
		Active           []any
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if port != defaultPort || state.Port != defaultPort || !state.Firewall || !state.Access || state.Active == nil || len(state.Addresses) == 0 {
		t.Errorf("unexpected state %s", data)
	}
	if strings.Contains(string(data), "secret") {
		t.Error("the access code must not be in the state")
	}
}

// A start that fails has to be in the log file: that is where one looks when nothing opens.
func TestStartErrorIsLogged(t *testing.T) {
	folder := t.TempDir()
	file, err := startLog(filepath.Join(folder, "server.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { log.SetOutput(os.Stderr); file.Close() }()
	log.Print("port 8895 is in use")
	data, _ := os.ReadFile(filepath.Join(folder, "server.log"))
	if !strings.Contains(string(data), "port 8895 is in use") {
		t.Errorf("not in the log: %q", data)
	}
}

func TestUpdateNote(t *testing.T) {
	var none *updates
	none.show()
	if none.newer() != "" {
		t.Error("without the window there is no update")
	}
	u, left := &updates{}, 0
	u.read(strings.NewReader("hello\nUpdate={\"available\":true,\"version\":\"9.1\",\"phase\":\"\"}\nUpdate=broken\n"), func() { left++ })
	if u.newer() != "9.1" || left != 0 {
		t.Errorf("version %q, left %d", u.newer(), left)
	}
	u.read(strings.NewReader("Update={\"available\":true,\"version\":\"9.1\",\"phase\":\"leaving\"}\nUpdate={\"available\":false,\"version\":\"\",\"phase\":\"\"}\n"), func() { left++ })
	if u.newer() != "" || left != 1 {
		t.Errorf("version %q, left %d", u.newer(), left)
	}
}
