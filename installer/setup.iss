#ifndef AppVersion
  #define AppVersion "1.0.0"
#endif
#define AppName "카카오톡 멀티 실행"
#define AppExeName "KakaoTalkMulti.exe"
#define AppPublisher "ryu982"
#define AppURL "https://github.com/ryu982/kakaotalk-multi"

[Setup]
AppId=KakaoTalkMulti
AppName={#AppName}
AppVersion={#AppVersion}
AppVerName={#AppName} {#AppVersion}
AppPublisher={#AppPublisher}
AppPublisherURL={#AppURL}
AppSupportURL={#AppURL}/issues
AppUpdatesURL={#AppURL}/releases
DefaultDirName={localappdata}\Programs\KakaoTalkMulti
DefaultGroupName={#AppName}
DisableProgramGroupPage=yes
DisableWelcomePage=no
OutputDir=..\dist
OutputBaseFilename=KakaoTalkMultiSetup
SetupIconFile=..\assets\icon.ico
UninstallDisplayIcon={app}\{#AppExeName}
UninstallDisplayName={#AppName}
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
PrivilegesRequired=lowest
CloseApplications=yes
CloseApplicationsFilter=*.exe
RestartApplications=no
VersionInfoVersion={#AppVersion}.0
VersionInfoProductName={#AppName}
VersionInfoDescription={#AppName} 설치 프로그램
VersionInfoCompany={#AppPublisher}

[Languages]
Name: "korean"; MessagesFile: "compiler:Languages\Korean.isl"
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"

[Files]
Source: "..\dist\{#AppExeName}"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\{#AppName}"; Filename: "{app}\{#AppExeName}"; IconFilename: "{app}\{#AppExeName}"
Name: "{autodesktop}\{#AppName}"; Filename: "{app}\{#AppExeName}"; IconFilename: "{app}\{#AppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#AppExeName}"; Description: "{cm:LaunchProgram,{#StringChange(AppName, '&', '&&')}}"; Flags: nowait postinstall skipifsilent

[InstallDelete]
Type: files; Name: "{app}\{#AppExeName}.old"
Type: files; Name: "{app}\{#AppExeName}.old.*"
Type: files; Name: "{app}\.KakaoTalkMulti-*.new"

[UninstallDelete]
Type: files; Name: "{app}\{#AppExeName}.old"
Type: files; Name: "{app}\{#AppExeName}.old.*"
Type: files; Name: "{app}\.KakaoTalkMulti-*.new"
Type: filesandordirs; Name: "{localappdata}\KakaoTalkMulti"
