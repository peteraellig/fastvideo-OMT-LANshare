package main

import (
	"strings"
	"testing"
)

func TestFirewallScript(t *testing.T) {
	script := firewallScript(9000)
	if strings.Contains(script, `"`) || strings.Contains(script, "%!") || !strings.Contains(script, "-LocalPort 9000") {
		t.Fatal(script)
	}
}
