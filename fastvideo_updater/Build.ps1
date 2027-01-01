# Tests and builds bin\fastvideo-update.exe. All Go modules must be in the module cache (GOPROXY=off), nothing is downloaded.
param([string]$Go = (Get-Command go.exe -ErrorAction Stop).Source, [switch]$SkipTests)
$ErrorActionPreference = 'Stop'
if (-not (Test-Path -LiteralPath $Go)) { $Go = (Get-Command go -ErrorAction Stop).Source }
$env:GOTOOLCHAIN = 'local'; $env:GOPROXY = 'off'; $env:CGO_ENABLED = '0'
Push-Location $PSScriptRoot
try {
    if (-not $SkipTests) {
        & $Go vet .
        if ($LASTEXITCODE -ne 0) { throw 'Go vet failed.' }
        & $Go test .
        if ($LASTEXITCODE -ne 0) { throw 'Tests failed.' }
    }
    & $Go build -buildvcs=false -trimpath -ldflags '-H=windowsgui -s -w' -o bin\fastvideo-update.exe .
    if ($LASTEXITCODE -ne 0) { throw 'Build failed.' }
} finally { Pop-Location }
Write-Host "$PSScriptRoot\bin\fastvideo-update.exe"
