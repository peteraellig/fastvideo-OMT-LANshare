package main

// fastvideo-update.exe (fastvideo_updater) looks for a newer version and asks in a window of its own. It reports
// "Update={json}" on stdout, "show" opens its window, and it ends with this program. Without the file there are no update notes.
// Only for the program with its window: as part of FastVideo IO-SDI-OMT that program has the update.

import (
	"bufio"
	"encoding/json"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

var updateFile = "https://fastvideo.ch/updates/omt-lanshare-version.json"

type updates struct {
	mu      sync.Mutex
	version string // the newer one, or empty
	input   io.WriteCloser
}

// startUpdates has to run before killChildrenOnExit: the setup of an update must outlive this program.
func startUpdates(exe, data string, leave func()) *updates {
	u := &updates{}
	helper := filepath.Join(filepath.Dir(exe), "fastvideo-update.exe")
	if _, err := os.Stat(helper); err != nil || version == "dev" {
		return u
	}
	cmd := exec.Command(helper, "-program", "omt-lanshare", "-name", windowTitle, "-version", version, "-file", updateFile,
		"-note", "All viewers are disconnected while the setup runs.", "-icon", exe, "-config", filepath.Join(data, "update.json"))
	input, err1 := cmd.StdinPipe()
	output, err2 := cmd.StdoutPipe()
	messages, err3 := cmd.StderrPipe()
	if err1 != nil || err2 != nil || err3 != nil {
		return u
	}
	if err := cmd.Start(); err != nil {
		log.Printf("Update: %v", err)
		return u
	}
	u.input = input
	go func() {
		lines := bufio.NewScanner(messages)
		for lines.Scan() {
			log.Printf("Update: %s", lines.Text())
		}
	}()
	go func() {
		u.read(output, leave)
		cmd.Wait()
	}()
	return u
}

func (u *updates) read(output io.Reader, leave func()) {
	lines := bufio.NewScanner(output)
	for lines.Scan() {
		text, ok := strings.CutPrefix(lines.Text(), "Update=")
		var state struct {
			Available      bool
			Version, Phase string
		}
		if !ok || json.Unmarshal([]byte(text), &state) != nil {
			continue
		}
		if !state.Available {
			state.Version = ""
		}
		u.mu.Lock()
		u.version = state.Version
		u.mu.Unlock()
		if state.Phase == "leaving" {
			leave()
		}
	}
}

func (u *updates) newer() string {
	if u == nil {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.version
}

// show opens the window of the update, on this PC.
func (u *updates) show() {
	if u != nil && u.input != nil {
		io.WriteString(u.input, "show\n")
	}
}
