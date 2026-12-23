# Builds the program (Build.ps1) and packs dist\FastVideo-OMT-LANshare-Setup-<version>.exe with Inno Setup.
param([string]$Go = 'Z:\FastvideoDirect\work\go-runtime\go\bin\go.exe')
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
& (Join-Path $root 'Build.ps1') -Go $Go
$version = ([IO.File]::ReadAllText((Join-Path $root 'VERSION'))).Trim()

$stage = Join-Path $env:TEMP "fvb2-setup-$version"
if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force }
New-Item -ItemType Directory -Force -Path "$stage\bin", "$stage\licenses" | Out-Null
foreach ($name in 'fvb.exe','fvb-media.exe','avcodec-62.dll','avutil-60.dll','swresample-6.dll','libomt.dll','libvmx.dll','libopus-0.dll') {
    Copy-Item -LiteralPath "$root\bin\$name" -Destination "$stage\bin"
}
# The Visual C++ runtime goes next to the program, so a fresh PC needs nothing else.
$vswhere = "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe"
$vs = & $vswhere -latest -products * -property installationPath
$crt = Get-ChildItem "$vs\VC\Redist\MSVC\*\x64\Microsoft.VC*.CRT" -Directory | Sort-Object FullName -Descending | Select-Object -First 1
foreach ($name in 'msvcp140.dll','vcruntime140.dll','vcruntime140_1.dll') {
    Copy-Item -LiteralPath (Join-Path $crt.FullName $name) -Destination "$stage\bin"
}
Copy-Item "$PSScriptRoot\fvb.ico", "$PSScriptRoot\Firewall.ps1", "$root\README.md" $stage

# License texts of what is delivered.
$licenses = "$stage\licenses"
Copy-Item "$PSScriptRoot\THIRD-PARTY-NOTICES.txt" $licenses
Copy-Item "$root\vendor\ffmpeg\LICENSE.txt" "$licenses\FFmpeg-LICENSE.txt"
Copy-Item "$root\vendor\omt\LICENSE.txt" "$licenses\OMT-LICENSE.txt"
Copy-Item "$root\native\LICENSE" "$licenses\SDI-reference-LICENSE.txt"
if (-not (Test-Path -LiteralPath $Go)) { $Go = (Get-Command go -ErrorAction Stop).Source }
Copy-Item (Join-Path (& $Go env GOROOT) 'LICENSE') "$licenses\Go-LICENSE.txt"
$cache = & $Go env GOMODCACHE
foreach ($line in (& $Go version -m "$root\bin\fvb.exe")) {
    if ($line -notmatch '^\s+dep\s+(\S+)\s+(\S+)') { continue }
    $module = $Matches[1]; $moduleVersion = $Matches[2]
    $license = Get-ChildItem -LiteralPath (Join-Path $cache "$module@$moduleVersion") -File -Filter 'LICENSE*' | Select-Object -First 1
    if ($license) { Copy-Item -LiteralPath $license.FullName (Join-Path $licenses (($module -replace '/', '_') + '-LICENSE.txt')) }
    else { Write-Warning "No license file: $module" }
}

$iscc = @("${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe", "$env:ProgramFiles\Inno Setup 7\ISCC.exe") |
    Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
if (-not $iscc) { throw 'Inno Setup not found.' }
& $iscc /Qp "/DAppVersion=$version" "/DPayloadDir=$stage" "$PSScriptRoot\FastVideo-Browser.iss"
if ($LASTEXITCODE -ne 0) { throw 'Setup build failed.' }
Remove-Item -LiteralPath $stage -Recurse -Force
Copy-Item -LiteralPath "$root\CHANGELOG.md" "$root\dist"
Write-Host "$root\dist\FastVideo-OMT-LANshare-Setup-$version.exe"
