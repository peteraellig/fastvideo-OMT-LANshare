package main

// Windows firewall: inbound rules for TCP and UDP of the one port and for the name (mDNS), only for the local network.

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

const ruleName = "FastVideo Browser2"

// firewallScript runs as administrator; it replaces the program's earlier rules.
// No double quotes inside: it is passed as one quoted argument.
func firewallScript(port int) string {
	return fmt.Sprintf("$ErrorActionPreference = 'Stop'; try { "+
		"Get-NetFirewallRule -DisplayName '%[1]s *' -ErrorAction SilentlyContinue | Remove-NetFirewallRule; "+
		"foreach ($p in 'TCP','UDP') { New-NetFirewallRule -DisplayName ('%[1]s ' + $p) -Direction Inbound -Action Allow "+
		"-Protocol $p -LocalPort %[2]d -Profile Any -RemoteAddress LocalSubnet | Out-Null }; "+
		"New-NetFirewallRule -DisplayName '%[1]s mDNS' -Direction Inbound -Action Allow -Protocol UDP -LocalPort 5353 -Profile Any -RemoteAddress LocalSubnet | Out-Null; "+
		"Write-Host 'Firewall opened for port %[2]d (TCP and UDP) and the network name, local network only.' "+
		"} catch { Write-Host $_ -ForegroundColor Red }; Read-Host 'Press Enter to close'", ruleName, port)
}

// openFirewall shows the Windows administrator prompt; whoever sits at the PC decides.
func openFirewall(port int) error {
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString("powershell.exe")
	arguments, err := windows.UTF16PtrFromString(`-NoProfile -Command "` + firewallScript(port) + `"`)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, arguments, nil, windows.SW_SHOWNORMAL)
}

// firewallOpen reports whether the rules exist for this port (reading needs no administrator).
func firewallOpen(port int) bool {
	for protocol, number := range map[string]int{"TCP": port, "UDP": port, "mDNS": 5353} {
		cmd := exec.Command("netsh")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: fmt.Sprintf(`netsh advfirewall firewall show rule name="%s %s"`, ruleName, protocol)}
		hidden(cmd)
		out, err := cmd.Output()
		if err != nil || !strings.Contains(string(out), strconv.Itoa(number)) {
			return false
		}
	}
	return true
}
