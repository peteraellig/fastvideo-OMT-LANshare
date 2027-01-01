# Builds the program (Build.ps1) and packs dist\FastVideo-OMT-LANshare-Setup-<version>.exe with Inno Setup.
param([string]$Go = (Get-Command go.exe -ErrorAction Stop).Source)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
& (Join-Path $root 'Build.ps1') -Go $Go
$version = ([IO.File]::ReadAllText((Join-Path $root 'VERSION'))).Trim()

$stage = Join-Path $env:TEMP "fvb2-setup-$version"
if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force }
& (Join-Path $PSScriptRoot 'Stage.ps1') -Stage $stage -Go $Go
# The update note is a program of its own (not in FastVideo IO-SDI-OMT, which has its own).
$updater = Join-Path $root 'fastvideo_updater'
& (Join-Path $updater 'Build.ps1') -Go $Go
Copy-Item -LiteralPath "$updater\bin\fastvideo-update.exe" "$stage\bin"

$iscc = @("${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe", "$env:ProgramFiles\Inno Setup 7\ISCC.exe") |
    Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
if (-not $iscc) { throw 'Inno Setup not found.' }
& $iscc /Qp "/DAppVersion=$version" "/DPayloadDir=$stage" "$PSScriptRoot\FastVideo-Browser.iss"
if ($LASTEXITCODE -ne 0) { throw 'Setup build failed.' }
Remove-Item -LiteralPath $stage -Recurse -Force
Copy-Item -LiteralPath "$root\CHANGELOG.md" "$root\dist"
& (Join-Path $updater 'Write-VersionFile.ps1') -Program omt-lanshare -Version $version -Repository fastvideo-OMT-LANshare `
    -Setup "$root\dist\FastVideo-OMT-LANshare-Setup-$version.exe"
Write-Host "$root\dist\FastVideo-OMT-LANshare-Setup-$version.exe"
