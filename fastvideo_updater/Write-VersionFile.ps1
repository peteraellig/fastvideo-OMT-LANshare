# Writes <Program>-version.json for a new setup: next to the setup and into the copy of the website (folder updates).
# Order when publishing: 1. the setup on GitHub (release v<version>, same file name), 2. this file at fastvideo.ch/updates/.
# Do not build the same version again after that: the checksum would no longer match.
param([Parameter(Mandatory)][string]$Program,   # as in -program of fastvideo-update.exe, for example io-sdi-omt
      [Parameter(Mandatory)][string]$Version,
      [Parameter(Mandatory)][string]$Setup,     # the finished setup
      [Parameter(Mandatory)][string]$Repository, # name of the repository on GitHub
      [string]$Site = '')
$ErrorActionPreference = 'Stop'
$base = "https://github.com/peteraellig/$Repository/releases"
$file = Get-Item -LiteralPath $Setup
$entry = [ordered]@{
    version = $Version
    url     = "$base/download/v$Version/$($file.Name)"
    sha256  = (Get-FileHash -LiteralPath $Setup -Algorithm SHA256).Hash.ToLower()
    size    = $file.Length
    notes   = "$base/tag/v$Version"
}
$text = ([ordered]@{ format = 1; programs = [ordered]@{ $Program = [ordered]@{ windows = $entry } } } | ConvertTo-Json -Depth 6).Replace("`r`n", "`n") + "`n"
$utf8 = New-Object Text.UTF8Encoding $false
$name = "$Program-version.json"
[IO.File]::WriteAllText((Join-Path $file.DirectoryName $name), $text, $utf8)
if ($Site -and (Test-Path -LiteralPath $Site)) {
    $folder = New-Item -ItemType Directory -Force -Path (Join-Path $Site 'updates')
    [IO.File]::WriteAllText((Join-Path $folder.FullName $name), $text, $utf8)
}
Write-Host "$name`: $Version"
