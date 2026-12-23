; Compiled by Build-Installer.ps1, which supplies AppVersion and PayloadDir.
#ifndef AppVersion
  #error AppVersion must be supplied by Build-Installer.ps1
#endif

[Setup]
AppId={{C7B0E4A2-6F1D-4B7E-9C35-8A21D4F0B6E9}
AppName=FastVideo OMT LANshare
AppVersion={#AppVersion}
AppPublisher=Peter Aellig
VersionInfoVersion={#AppVersion}
DefaultDirName={autopf}\FastVideo OMT LANshare
DefaultGroupName=FastVideo OMT LANshare
DisableProgramGroupPage=yes
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0
OutputDir=..\dist
OutputBaseFilename=FastVideo-OMT-LANshare-Setup-{#AppVersion}
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
SetupIconFile=fvb.ico
UninstallDisplayIcon={app}\fvb.ico
CloseApplications=no

[Tasks]
Name: "desktopicon"; Description: "Desktop shortcut"
Name: "firewall"; Description: "Open the Windows firewall for the local network (port 8895 and the name fastvideo.local)"

[Files]
Source: "{#PayloadDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{group}\FastVideo OMT LANshare"; Filename: "{app}\bin\fvb.exe"; WorkingDir: "{app}\bin"; IconFilename: "{app}\fvb.ico"
Name: "{autodesktop}\FastVideo OMT LANshare"; Filename: "{app}\bin\fvb.exe"; WorkingDir: "{app}\bin"; IconFilename: "{app}\fvb.ico"; Tasks: desktopicon

[Run]
Filename: "{sys}\WindowsPowerShell\v1.0\powershell.exe"; Parameters: "-NoProfile -ExecutionPolicy Bypass -File ""{app}\Firewall.ps1"""; Flags: runhidden; Tasks: firewall; StatusMsg: "Opening the firewall..."
Filename: "{app}\bin\fvb.exe"; WorkingDir: "{app}\bin"; Description: "Start FastVideo OMT LANshare"; Flags: postinstall nowait skipifsilent

[UninstallRun]
Filename: "{sys}\WindowsPowerShell\v1.0\powershell.exe"; Parameters: "-NoProfile -ExecutionPolicy Bypass -File ""{app}\Firewall.ps1"" -Remove"; Flags: runhidden; RunOnceId: "firewall"

[Code]
{ Ends a running FastVideo OMT LANshare of THIS installation, so that its files can be replaced or removed. }
procedure StopProgram;
var Code: Integer; Folder: String;
begin
  Folder := ExpandConstant('{app}\bin\');
  StringChangeEx(Folder, '''', '''''', True);
  Exec(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'),
    '-NoProfile -Command "Get-Process fvb,fvb-media -ErrorAction SilentlyContinue | Where-Object { $_.Path -and $_.Path.StartsWith(''' +
    Folder + ''', [StringComparison]::OrdinalIgnoreCase) } | Stop-Process -Force; Start-Sleep -Milliseconds 500"',
    '', SW_HIDE, ewWaitUntilTerminated, Code);
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  StopProgram;
  Result := '';
end;

function InitializeUninstall(): Boolean;
begin
  StopProgram;
  Result := True;
end;
