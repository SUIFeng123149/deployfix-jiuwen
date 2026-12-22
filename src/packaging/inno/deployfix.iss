; deployfix.iss —— 妙手（DeployFix）的 Inno Setup 6 安装脚本。
;
; 设计（与 MSI 同一条纪律，见 docs/release/installer-inno.md）：
;   Inno 只做**壳**：原生向导（语言 / 欢迎 / 安装位置 / 任务 / 进度 / 完成五页）、标准卸载项、
;   /VERYSILENT 与 /LOADINF 这类企业入口、免管理员 perUser 落点。真正的安装动作仍由载荷里的
;   DeployFix-Setup.exe /S 完成（internal/install，与命令行那条路同一份实现）。
;
; 为什么是「套一层」而不是「在 Inno 里重写安装」：
;   铺文件 / 写 install.json / 装后自检 / 失败回滚 / 停掉正在跑的妙手 / 登记 ARP /
;   铺引擎分发包 / 处理 Docker —— 这些判据只有一份（internal/install 与 internal/install/win）。
;   Inno 里再写一遍 = 第二份实现，两条判据必然分叉（DECISIONS D29 / D34）。
;
; 时序（踩过两次才定下来）：载荷用 dontcopy 打进包、在 PrepareToInstall 里
;   ExtractTemporaryFile 摊出来，然后跑内层安装 —— 失败时 Inno 走自己的错误页（一句人话，
;   可退回上一步改目录），而不是抛异常变成 Runtime error (at 5:802)（第一次实测就是这样）。
;
; 构建：src/scripts/build-inno.sh（版本取 pyproject.toml；产物落 dist/gobuild/）
; 载荷目录约定：dist/gobuild/payload/{DeployFix-Setup.exe, deployfix.ico, deployfix-engine.zip}

; 载荷目录（命令行 `/DPayloadDir=<dir>` 传；默认相对本文件所在的 payload/）
#ifndef PayloadDir
  #define PayloadDir "payload"
#endif

#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif
#define AppName "妙手（DeployFix）"
#define AppPublisher "DeployFix Project"

[Setup]
; AppId 一经发布永不改（决定「应用和功能」里哪一版覆盖哪一版）。
AppId={{8F2C6D41-5B7A-4E3C-9D21-6A0C4E7B1F52}
AppName={#AppName}
AppVersion={#AppVersion}
AppVerName={#AppName} {#AppVersion}
AppPublisher={#AppPublisher}
DefaultDirName={localappdata}\DeployFix
DefaultGroupName=妙手（DeployFix）
DisableProgramGroupPage=yes
; 免管理员（与 exe / MSI 同一条：perUser）。需要管理员的只有 Docker 那一步，而提权永不代跑（D4）。
PrivilegesRequired=lowest
; 只做 64 位（载荷是 windows-x86_64）。
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
WizardStyle=modern
SetupIconFile={#PayloadDir}\deployfix.ico
UninstallDisplayIcon={app}\app\DeployFix\DeployFix.exe
UninstallDisplayName={#AppName}
; 卸载信息与 unins000.exe 不放在安装根里：安装根整个是内层安装器的地盘
; （它覆盖安装时 RemoveAll(root)）。
UninstallFilesDir={localappdata}\DeployFixInno
Compression=lzma2/max
SolidCompression=yes
OutputBaseFilename=deployfix-inno-windows-x86_64-{#AppVersion}
; 关掉「检测到正在运行的程序」那一页：内层安装自己有「先停掉本根里在跑的妙手」。
CloseApplications=no
RestartApplications=no
ChangesAssociations=no
ChangesEnvironment=no
AllowNoIcons=yes
UsePreviousTasks=yes

[Languages]
Name: "chinesesimplified"; MessagesFile: "ChineseSimplified.isl"
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: checkedonce
Name: "openafter"; Description: "安装完成后打开妙手"; GroupDescription: "安装完成后:"; Flags: checkedonce
Name: "dockeryes"; Description: "启动 Docker 并等它就绪（容器化部署需要）"; GroupDescription: "容器环境:"; Flags: unchecked

[Files]
; 载荷只有一个文件：编好真载荷的 DeployFix-Setup.exe（client zip + engine zip 都在它肚子里）。
; dontcopy = 交给 [Code] 在 PrepareToInstall 里摊到 {tmp}（不是安装到 {app}）。
Source: "{#PayloadDir}\DeployFix-Setup.exe"; Flags: dontcopy
Source: "{#PayloadDir}\deployfix.ico"; Flags: dontcopy
; 引擎分发包：摊到内层 Setup.exe 旁边，内层安装器才找得到它、才会铺到 <安装根>\engine.zip。
; dontcopy 的文件名在 {tmp} 是**原名**，所以这里必须是 deployfix-engine.zip（内层的认法之一）。
Source: "{#PayloadDir}\deployfix-engine.zip"; Flags: dontcopy

[Icons]
; 开始菜单/桌面都指向装好之后的 DeployFix.vbs（与 exe 安装器同一个入口，双击不闪黑框）。
Name: "{group}\妙手（DeployFix）"; Filename: "{sys}\wscript.exe"; Parameters: """{app}\DeployFix.vbs"""; WorkingDir: "{app}"; IconFilename: "{app}\app\DeployFix\DeployFix.exe"; Comment: "部署托底 · 排障 · 环境自检"
Name: "{group}\卸载 妙手（DeployFix）"; Filename: "{uninstallexe}"
Name: "{autodesktop}\妙手（DeployFix）"; Filename: "{sys}\wscript.exe"; Parameters: """{app}\DeployFix.vbs"""; WorkingDir: "{app}"; IconFilename: "{app}\app\DeployFix\DeployFix.exe"; Tasks: desktopicon

[Run]
; 装完自动打开（勾了才有，且只在装成功时跑）。
Filename: "{sys}\wscript.exe"; Parameters: """{app}\DeployFix.vbs"""; WorkingDir: "{app}"; Flags: nowait; Tasks: openafter; Check: InstalledOK

[UninstallRun]
; 卸载先交回内层实现（删 app/、启动器、install.json、旧 ARP 项）；出错不阻断。
Filename: "{app}\app\DeployFix\DeployFix.exe"; Parameters: "uninstall-client --root ""{app}"""; Flags: runhidden waituntilterminated; RunOnceId: "DeployFixUninstall"

[UninstallDelete]
Type: filesandordirs; Name: "{app}\app"
Type: files; Name: "{app}\DeployFix.vbs"
Type: files; Name: "{app}\DeployFix.cmd"
Type: files; Name: "{app}\README.txt"
Type: files; Name: "{app}\install.json"
Type: files; Name: "{app}\install.log"
Type: files; Name: "{app}\uninstall.cmd"
Type: files; Name: "{app}\engine.zip"
Type: dirifempty; Name: "{app}"

[Code]
var
  // Installed = 内层安装真的成功了：[Run] 的自动打开只在它为真时跑
  // （失败还弹一个应用窗口，是最容易被当成「装好了」的假象）。
  Installed: Boolean;
  // InnerLog 是内层安装的 stdout/stderr 落点（失败时把最后几行原样贴给用户）。
  InnerLog: String;

function InstalledOK(): Boolean;
begin
  Result := Installed;
end;

function InnerExe(): String;
begin
  Result := ExpandConstant('{tmp}\DeployFix-Setup.exe');
end;

// 内层安装的参数：
//   安装位置 = Inno 的应用目录（用户选的那个）；
//   快捷方式 = 交给 Inno（--no-shortcut）：[Icons] 里有开始菜单 + 桌面，内层再建一份就是两份图标；
//   Docker   = 勾了「启动 Docker」走 --with-docker，没勾走 --no-docker；
//   自动打开 = 不交给内层（静默那条路刻意不弹窗），由 [Run] 按任务做。
function InnerParams(): String;
var
  Docker: String;
begin
  if IsTaskSelected('dockeryes') then
    Docker := ' --with-docker'
  else
    Docker := ' --no-docker';
  Result := '/S --root "' + ExpandConstant('{app}') + '" --no-shortcut' + Docker;
end;

// RunInner 跑一次内层安装：返回空串 = 成功，非空 = 给用户看的那句话。
//   PrepareToInstall 就是为这种「装之前先做一件可能失败的事」准备的：返回非空会让向导
//   停在错误页，用户可以退回上一步改安装位置。
function RunInner(): String;
var
  Code: Integer;
  Cmd: String;
  Lines: TArrayOfString;
  I, From, Total: Integer;
  Tail: String;
begin
  Result := '';
  ExtractTemporaryFile('DeployFix-Setup.exe');
  // 引擎分发包是可选的（构建时没给就没有这一份）：有就摊到内层 exe 旁边。
  ExtractTemporaryFile('deployfix-engine.zip');
  InnerLog := ExpandConstant('{tmp}\inner-install.log');
  Cmd := '/c ""' + InnerExe() + '" ' + InnerParams() + ' > "' + InnerLog + '" 2>&1"';
  Log('运行内层安装：' + InnerExe() + ' ' + InnerParams());
  if not Exec(ExpandConstant('{cmd}'), Cmd, '', SW_HIDE, ewWaitUntilTerminated, Code) then
  begin
    Result := '起不了内层安装程序（' + InnerExe() + '）：这个安装包不完整。';
    exit;
  end;
  Log('内层安装退出码：' + IntToStr(Code));
  if Code = 0 then
  begin
    Installed := True;
    exit;
  end;
  // 失败：把内层最后几行原样带上（那几句本来就是写给用户看的）。
  Tail := '';
  if LoadStringsFromFile(InnerLog, Lines) then
  begin
    Total := GetArrayLength(Lines);
    From := 0;
    if Total > 12 then
      From := Total - 12;
    for I := From to Total - 1 do
      Tail := Tail + #13#10 + '    ' + Lines[I];
  end;
  Result := '妙手没装成功（内层退出码 ' + IntToStr(Code) + '）。可以退回上一步换一个安装位置再试；' +
    '安装位置不要太浅（不要直接建在盘符根下：D:\DeployFix 不行，D:\Apps\DeployFix 可以）。' +
    Chr(13) + Chr(10) + '内层最后几行：' + Tail;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := RunInner();
end;

// 旧 exe 安装器自己写的那一条 HKCU ARP（...\Uninstall\DeployFix）与 Inno 自己那条会并存，
//   两条「应用和功能」= 用户看到两个妙手。装完与卸载后各清一次（幂等）。
//   如实登记的边界：应用内更新（update --from）会把内层那条重新写回来 ⇒ 更新之后又会看到两条；
//   这与 MSI 那份（docs/release/installer-msi.md §7）是同一个已知边界。
procedure RemoveLegacyArp();
begin
  if RegKeyExists(HKEY_CURRENT_USER, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\DeployFix') then
    RegDeleteKeyIncludingSubkeys(HKEY_CURRENT_USER, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\DeployFix');
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then
    RemoveLegacyArp();
end;
