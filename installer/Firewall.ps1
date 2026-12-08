# Used by the setup (as administrator). Same rules as the "Open firewall" button of the setup page.
# Existing rules are left alone, so that an update keeps a changed port.
param([switch]$Remove, [int]$Port = 8895)
$ErrorActionPreference = 'Stop'
$name = 'FastVideo Browser2'
$existing = @(Get-NetFirewallRule -DisplayName "$name *" -ErrorAction SilentlyContinue)
if ($Remove) {
    $existing | Remove-NetFirewallRule
    return
}
if ($existing.Count -gt 0) { return }
foreach ($rule in @(@('TCP', 'TCP', $Port), @('UDP', 'UDP', $Port), @('mDNS', 'UDP', 5353))) {
    New-NetFirewallRule -DisplayName "$name $($rule[0])" -Direction Inbound -Action Allow -Protocol $rule[1] `
        -LocalPort $rule[2] -Profile Any -RemoteAddress LocalSubnet | Out-Null
}
