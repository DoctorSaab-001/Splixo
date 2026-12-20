#define AppName "Splixo"
#ifndef AppVersion
  #define AppVersion "1.3.0"
#endif
#ifndef StageDir
  #define StageDir "..\dist\win-stage"
#endif

[Setup]
AppId={{93C2A0A7-6E1B-4A4D-8DAE-3F111CC19B3C}
AppName={#AppName}
AppVersion={#AppVersion}
AppPublisher=A2L
AppMutex=Splixo.exe
CloseApplications=yes
DefaultDirName={autopf}\Splixo
DefaultGroupName=Splixo
UninstallDisplayIcon={app}\Splixo.exe
OutputDir=..\dist\installers
OutputBaseFilename=Splixo-{#AppVersion}-windows-x64-setup
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
PrivilegesRequired=admin
Compression=lzma2
SolidCompression=yes
WizardStyle=modern

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut"; GroupDescription: "Additional shortcuts:"

[Files]
Source: "{#StageDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[InstallDelete]
Type: files; Name: "{app}\Splixo.exe"

[Icons]
Name: "{group}\Splixo"; Filename: "{app}\Splixo.exe"; WorkingDir: "{app}"
Name: "{autodesktop}\Splixo"; Filename: "{app}\Splixo.exe"; WorkingDir: "{app}"; Tasks: desktopicon

[Run]
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""Splixo Firewall - Inbound"" dir=in action=allow program=""{app}\Splixo.exe"" enable=yes profile=any"; Flags: runhidden waituntilterminated
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""Splixo Firewall - Outbound"" dir=out action=allow program=""{app}\Splixo.exe"" enable=yes profile=any"; Flags: runhidden waituntilterminated
Filename: "{app}\Splixo.exe"; Description: "Launch Splixo"; Flags: postinstall nowait skipifsilent

[Registry]
Root: HKA; Subkey: "Software\Classes\magnet"; ValueType: string; ValueName: ""; ValueData: "URL:Magnet URI"; Flags: uninsdeletekey
Root: HKA; Subkey: "Software\Classes\magnet"; ValueType: string; ValueName: "URL Protocol"; ValueData: ""
Root: HKA; Subkey: "Software\Classes\magnet\shell\open\command"; ValueType: string; ValueName: ""; ValueData: """{app}\Splixo.exe"" ""%1"""
Root: HKA; Subkey: "Software\Classes\.torrent"; ValueType: string; ValueName: ""; ValueData: "Splixo.Torrent"; Flags: uninsdeletekey
Root: HKA; Subkey: "Software\Classes\Splixo.Torrent"; ValueType: string; ValueName: ""; ValueData: "Torrent file"; Flags: uninsdeletekey
Root: HKA; Subkey: "Software\Classes\Splixo.Torrent\DefaultIcon"; ValueType: string; ValueName: ""; ValueData: "{app}\Splixo.exe,0"
Root: HKA; Subkey: "Software\Classes\Splixo.Torrent\shell\open\command"; ValueType: string; ValueName: ""; ValueData: """{app}\Splixo.exe"" ""%1"""

[Code]
procedure RemoveFirewallRule(const Direction: String);
var
  ExitCode: Integer;
begin
  Exec(ExpandConstant('{sys}\netsh.exe'),
    'advfirewall firewall delete rule name="Splixo Legacy Firewall - ' + Direction + '"',
    '', SW_HIDE, ewWaitUntilTerminated, ExitCode);
  Exec(ExpandConstant('{sys}\netsh.exe'),
    'advfirewall firewall delete rule name="Splixo Firewall - ' + Direction + '"',
    '', SW_HIDE, ewWaitUntilTerminated, ExitCode);
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssInstall then begin
    RemoveFirewallRule('Inbound');
    RemoveFirewallRule('Outbound');
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usUninstall then begin
    RemoveFirewallRule('Inbound');
    RemoveFirewallRule('Outbound');
  end;
end;
