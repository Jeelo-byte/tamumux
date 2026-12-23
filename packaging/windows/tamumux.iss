; TamuMux per-user Windows installer (Inno Setup 6/7)
; Compile from packaging/scripts/build-windows.ps1 so DistDir and version are defined.

#ifndef MyAppVersion
  #define MyAppVersion "2.0.0"
#endif
#ifndef MyAppNumericVersion
  #define MyAppNumericVersion "2.0.0.0"
#endif
#ifndef DistDir
  #define DistDir "..\..\dist\windows-amd64"
#endif
#ifndef OutputDir
  #define OutputDir "..\..\dist"
#endif

#define MyAppName "TamuMux"
#define MyAppPublisher "TamuMux"
#define MyAppExeName "tamumux-desktop.exe"
#define MyAppCLIName "tamumux.exe"
#define MyAppDaemonName "tamumuxd.exe"

[Setup]
AppId={{8F3C2A91-6B47-4E1D-9C58-2A7F0D4B91E3}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppVerName={#MyAppName} {#MyAppVersion}
AppPublisher={#MyAppPublisher}
DefaultDirName={localappdata}\Programs\TamuMux
DefaultGroupName={#MyAppName}
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog
OutputDir={#OutputDir}
OutputBaseFilename=TamuMux-Setup-{#MyAppVersion}-windows-amd64
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
ChangesEnvironment=yes
SetupIconFile=..\..\assets\icon.ico
UninstallDisplayIcon={app}\{#MyAppExeName}
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
CloseApplications=yes
RestartApplications=no
UsePreviousAppDir=yes
DirExistsWarning=no
AllowUNCPath=no
SetupLogging=yes
VersionInfoVersion={#MyAppNumericVersion}
MinVersion=10.0

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "Create a &desktop shortcut"; GroupDescription: "Shortcuts:"; Flags: unchecked
Name: "startatlogin"; Description: "Start TamuMux daemon when I log in"; GroupDescription: "Startup:"; Flags: unchecked
Name: "addtopath"; Description: "Add TamuMux to my user PATH"; GroupDescription: "Command line:"; Flags: checkedonce

[Files]
Source: "{#DistDir}\tamumuxd.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#DistDir}\tamumux.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#DistDir}\tamumux-desktop.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#DistDir}\tamumux-updater.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#DistDir}\plugins\opencode-tamumux\*"; DestDir: "{app}\plugins\opencode-tamumux"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{group}\TamuMux"; Filename: "{app}\{#MyAppExeName}"; WorkingDir: "{app}"
Name: "{group}\TamuMux CLI"; Filename: "{app}\{#MyAppCLIName}"; WorkingDir: "{app}"
Name: "{group}\Uninstall TamuMux"; Filename: "{uninstallexe}"
Name: "{autodesktop}\TamuMux"; Filename: "{app}\{#MyAppExeName}"; Tasks: desktopicon

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "TamuMuxDaemon"; ValueData: """{app}\{#MyAppDaemonName}"" --profile ""default"""; Flags: uninsdeletevalue; Tasks: startatlogin
Root: HKCU; Subkey: "Software\TamuMux"; ValueType: string; ValueName: "InstallDir"; ValueData: "{app}"; Flags: uninsdeletekey
Root: HKCU; Subkey: "Software\TamuMux"; ValueType: string; ValueName: "PackageManager"; ValueData: "inno"; Flags: uninsdeletekey

[Run]
Filename: "{app}\{#MyAppCLIName}"; Parameters: "init"; Flags: runhidden
Filename: "{app}\{#MyAppExeName}"; Description: "Open TamuMux"; Flags: postinstall nowait skipifsilent

[UninstallDelete]
Type: filesandordirs; Name: "{app}\plugins\opencode-tamumux"

[Code]
const
  EnvironmentKey = 'Environment';

function NormalizePathEntry(const S: string): string;
begin
  Result := UpperCase(RemoveBackslashUnlessRoot(Trim(S)));
end;

function PathContains(const Paths, Entry: string): Boolean;
var
  Haystack, Needle: string;
begin
  Needle := ';' + NormalizePathEntry(Entry) + ';';
  Haystack := ';' + UpperCase(Paths) + ';';
  Result := Pos(Needle, Haystack) > 0;
end;

function EnvAddPath(const Path: string): Boolean;
var
  Paths: string;
begin
  Result := False;
  if not RegQueryStringValue(HKEY_CURRENT_USER, EnvironmentKey, 'Path', Paths) then
    Paths := '';
  if PathContains(Paths, Path) then
    Exit;
  if (Paths <> '') and (Paths[Length(Paths)] <> ';') then
    Paths := Paths + ';';
  Paths := Paths + Path;
  if not RegWriteExpandStringValue(HKEY_CURRENT_USER, EnvironmentKey, 'Path', Paths) then
  begin
    if not RegWriteStringValue(HKEY_CURRENT_USER, EnvironmentKey, 'Path', Paths) then
      Exit;
  end;
  Result := True;
end;

procedure EnvRemovePath(const Path: string);
var
  Paths, Rebuilt, Part: string;
  P: Integer;
  Target: string;
begin
  if not RegQueryStringValue(HKEY_CURRENT_USER, EnvironmentKey, 'Path', Paths) then
    Exit;
  Target := NormalizePathEntry(Path);
  Rebuilt := '';
  Paths := Paths + ';';
  while Paths <> '' do
  begin
    P := Pos(';', Paths);
    if P = 0 then
      Break;
    Part := Trim(Copy(Paths, 1, P - 1));
    Delete(Paths, 1, P);
    if Part = '' then
      Continue;
    if NormalizePathEntry(Part) = Target then
      Continue;
    if Rebuilt <> '' then
      Rebuilt := Rebuilt + ';';
    Rebuilt := Rebuilt + Part;
  end;
  if not RegWriteExpandStringValue(HKEY_CURRENT_USER, EnvironmentKey, 'Path', Rebuilt) then
    RegWriteStringValue(HKEY_CURRENT_USER, EnvironmentKey, 'Path', Rebuilt);
end;

procedure DeleteLegacyRunValue;
begin
  { Older installers registered the daemon under TamuMux; in-app autostart uses TamuMuxDaemon. }
  RegDeleteValue(HKEY_CURRENT_USER, 'Software\Microsoft\Windows\CurrentVersion\Run', 'TamuMux');
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then
  begin
    DeleteLegacyRunValue;
    if WizardIsTaskSelected('addtopath') then
    begin
      if EnvAddPath(ExpandConstant('{app}')) then
        RegWriteStringValue(HKEY_CURRENT_USER, 'Software\TamuMux', 'AddedToPath', '1');
    end;
  end;
end;

function PurgeUserDataRequested: Boolean;
var
  Answer: Integer;
begin
  Result := False;
  if UninstallSilent then
    Exit;
  Answer := MsgBox('Also delete TamuMux user data, keys, history, and settings in ' +
    ExpandConstant('{localappdata}\TamuMux') + '?' + #13#10 + #13#10 +
    'This cannot be undone. Choose No to keep accounts, vault secrets, and usage history.',
    mbConfirmation, MB_YESNO or MB_DEFBUTTON2);
  Result := Answer = IDYES;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  DataDir, AddedToPath: string;
begin
  if CurUninstallStep = usUninstall then
  begin
    RegDeleteValue(HKEY_CURRENT_USER, 'Software\Microsoft\Windows\CurrentVersion\Run', 'TamuMux');
    RegDeleteValue(HKEY_CURRENT_USER, 'Software\Microsoft\Windows\CurrentVersion\Run', 'TamuMuxDaemon');
    AddedToPath := '';
    if RegQueryStringValue(HKEY_CURRENT_USER, 'Software\TamuMux', 'AddedToPath', AddedToPath) then
    begin
      if AddedToPath = '1' then
        EnvRemovePath(ExpandConstant('{app}'));
    end;
  end;
  if CurUninstallStep = usPostUninstall then
  begin
    DataDir := ExpandConstant('{localappdata}\TamuMux');
    if PurgeUserDataRequested then
    begin
      if DirExists(DataDir) then
        DelTree(DataDir, True, True, True);
    end;
  end;
end;

function InitializeUninstall(): Boolean;
begin
  Result := True;
end;
