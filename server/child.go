package main

// Running as part of another program (FastVideo IO-SDI-OMT): no window, the state as one line of JSON on stdout
// whenever it changes, and the end when that program says "stop" or is gone (stdin closes).

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// childState is what the other program shows; the setup page has the rest.
func (s *server) childState(firewall bool) ([]byte, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, _ := json.Marshal(map[string]any{"port": s.settings.Port, "addresses": addresses(s.settings), "firewall": firewall,
		"access": s.settings.Access != "", "viewers": len(s.viewers), "active": s.active()})
	return data, s.settings.Port
}

func (s *server) report(out io.Writer) {
	var last string
	var checked time.Time
	firewall, checkedPort := false, 0
	for {
		data, port := s.childState(firewall)
		// Asking the firewall starts three small programs: only for a new port, and now and then while it is closed.
		if port != checkedPort || !firewall && time.Since(checked) > 15*time.Second {
			firewall, checkedPort, checked = firewallOpen(port), port, time.Now()
			data, _ = s.childState(firewall)
		}
		if text := string(data); text != last {
			last = text
			if _, err := fmt.Fprintf(out, "Status=%s\n", text); err != nil {
				return
			}
		}
		time.Sleep(time.Second)
	}
}

// waitForStop returns when the other program sends "stop" or has ended.
func waitForStop(in io.Reader) {
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		if lines.Text() == "stop" {
			return
		}
	}
}
