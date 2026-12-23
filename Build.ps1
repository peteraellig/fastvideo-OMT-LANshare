# Builds bin\fvb-media.exe (C++, GPU) and bin\fvb.exe (Go server). Needs Visual Studio with C++ and a Go SDK.
# All Go modules must already be in the module cache (GOPROXY=off), nothing is downloaded.
param([string]$Go = 'Z:\FastvideoDirect\work\go-runtime\go\bin\go.exe',
      [switch]$SkipNative)
$ErrorActionPreference = 'Stop'
$root = $PSScriptRoot
$bin = Join-Path $root 'bin'
$obj = Join-Path $env:TEMP 'fvb2-build'
New-Item -ItemType Directory -Force -Path $bin,$obj | Out-Null
$version = ([IO.File]::ReadAllText((Join-Path $root 'VERSION'))).Trim()
if ($version -notmatch '^[0-9.]+$') { throw "Unexpected VERSION content: $version" }

if (-not $SkipNative) {
    $vswhere = "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe"
    $vs = & $vswhere -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
    if (-not $vs) { throw 'Visual Studio with C++ tools not found.' }
    $tools = Get-ChildItem "$vs\VC\Tools\MSVC\*\bin\Hostx64\x64" | Sort-Object FullName -Descending | Select-Object -First 1
    $ffmpeg = Join-Path $root 'vendor\ffmpeg'
    $omt = Join-Path $root 'vendor\omt'
    $imports = @()
    foreach ($name in 'avcodec-62','avutil-60') {
        $dll = Join-Path $ffmpeg "runtime\$name.dll"
        $exports = & "$($tools.FullName)\dumpbin.exe" /nologo /exports $dll
        $names = @($exports | ForEach-Object { if ($_ -match '^\s+\d+\s+[0-9A-F]+\s+[0-9A-F]+\s+(\w+)\s*$') { $Matches[1] } })
        if ($names.Count -lt 10) { throw "Cannot read exports from $name" }
        [IO.File]::WriteAllText("$obj\$name.def", "LIBRARY $name.dll`nEXPORTS`n" + ($names -join "`n"))
        & "$($tools.FullName)\lib.exe" /nologo /machine:x64 "/def:$obj\$name.def" "/out:$obj\$name.lib" | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'Import library failed.' }
        $imports += "`"$obj\$name.lib`""
    }
    $command = "@call `"$vs\VC\Auxiliary\Build\vcvars64.bat`" >nul`r`n"
    $command += "cl /nologo /utf-8 /std:c++20 /EHsc /W3 /MD /O2 /DWIN32_LEAN_AND_MEAN /DFVB_VERSION=\`"$version\`" /I`"$ffmpeg\include`" /I`"$omt`" `"$root\native\media.cpp`" /Fo`"$obj\media.obj`" /Fe`"$bin\fvb-media.exe`" /link $($imports -join ' ') `"$omt\libomt.lib`" d3d11.lib dxgi.lib d3dcompiler.lib ole32.lib oleaut32.lib`r`nexit /b %errorlevel%`r`n"
    [IO.File]::WriteAllText("$obj\build.cmd", $command)
    & $env:ComSpec /d /c "$obj\build.cmd"
    if ($LASTEXITCODE -ne 0) { throw 'Media build failed.' }
    Copy-Item "$ffmpeg\runtime\*.dll","$omt\libomt.dll","$omt\libvmx.dll","$root\vendor\opus\libopus-0.dll" $bin -Force
}

# Program icon as a Windows resource; the Go linker picks the .syso up.
$vswhere = "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe"
$vs = & $vswhere -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
$icon = (Join-Path $root 'installer\fvb.ico').Replace('\', '/')
[IO.File]::WriteAllText("$obj\fvb.rc", "1 ICON `"$icon`"`r`n")
$command = "@call `"$vs\VC\Auxiliary\Build\vcvars64.bat`" >nul`r`nrc /nologo /fo `"$obj\fvb.res`" `"$obj\fvb.rc`" || exit /b 1`r`n"
$command += "cvtres /nologo /machine:x64 /out:`"$root\server\rsrc_windows_amd64.syso`" `"$obj\fvb.res`"`r`nexit /b %errorlevel%`r`n"
[IO.File]::WriteAllText("$obj\icon.cmd", $command)
& $env:ComSpec /d /c "$obj\icon.cmd"
if ($LASTEXITCODE -ne 0) { throw 'Icon resource failed.' }
# cvtres adds "absolute" marker symbols (section -1) which the Go linker rejects: make them empty entries.
$syso = "$root\server\rsrc_windows_amd64.syso"
$bytes = [IO.File]::ReadAllBytes($syso)
$table = [BitConverter]::ToInt32($bytes, 8)
for ($i = 0; $i -lt [BitConverter]::ToInt32($bytes, 12); $i++) {
    $at = $table + 18 * $i
    if ([BitConverter]::ToInt16($bytes, $at + 12) -eq -1) { $bytes[$at + 12] = 0; $bytes[$at + 13] = 0 }
    $i += $bytes[$at + 17]   # auxiliary records of this symbol
}
[IO.File]::WriteAllBytes($syso, $bytes)

if (-not (Test-Path -LiteralPath $Go)) { $Go = (Get-Command go -ErrorAction Stop).Source }
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
$env:CGO_ENABLED = '0'
Push-Location (Join-Path $root 'server')
try {
    & $Go test ./...
    if ($LASTEXITCODE -ne 0) { throw 'Server tests failed.' }
    & $Go vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'Go vet failed.' }
    & $Go build -buildvcs=false -trimpath -ldflags "-H=windowsgui -X main.version=$version" -o (Join-Path $bin 'fvb.exe') .
    if ($LASTEXITCODE -ne 0) { throw 'Server build failed.' }
} finally { Pop-Location }
Write-Host "FastVideo OMT LANshare $version built in $bin"
