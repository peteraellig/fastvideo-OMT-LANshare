# Collects everything that is delivered (program, C++ runtime, firewall script, licenses) in the folder -Stage.
# Used by Build-Installer.ps1 and by the setup of FastVideo IO-SDI-OMT. Build.ps1 must have run before.
param([Parameter(Mandatory)][string]$Stage,
      [string]$Go = (Get-Command go.exe -ErrorAction Stop).Source)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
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
