; deployfix-jiuwen.iss —— deployfix-jiuwen（openJiuwen DEMO）的 Inno Setup 6 安装脚本。
;
; 与 deployfix.iss 的关系：**同一套壳，只换身份与启动器**。
;   · 身份（AppId / AppName / 默认目录 / 卸载信息目录 / 产物名）不同 ⇒ 两版可以并存、各自卸载；
;   · 安装动作仍然全部交给内层 DeployFix-Setup.exe /S（internal/install 一份实现，D29 / D34）；
;   · 唯一的功能差异：启动器自带 DEPLOYFIX_HOME（数据隔离），见 variant/DeployFix-Jiuwen.vbs。
;
; 为什么参赛版要单独给启动器（普通版不需要）：
;   内层安装器写的 DeployFix.vbs **不设任何环境变量** ⇒ 双击启动时 DEPLOYFIX_HOME 不存在，
;   程序落回 %USERPROFILE%\.deployfix，与普通版共用会话/知识库/已部署项目。而 DEPLOYFIX_HOME
;   是数据根的**唯一**外部覆盖途径（src/internal/install/client.go:102 ClientDataRoot）。
;   所以参赛版另铺 DeployFix-Jiuwen.vbs（设 DEPLOYFIX_HOME=%LOCALAPPDATA%\DeployFix-Jiuwen-data），
;   快捷方式、装完自动打开、开始菜单全部指向它。
;
; 为什么数据根落在 %LOCALAPPDATA%（而不是上一版那样放在安装根里的 data\）：
;   内层安装器的覆盖安装会**整个清空安装根**（src/internal/install/client.go:511 RemoveAll）⇒
;   数据放在安装根里，每次升级都会被一起删掉。放在安装根外，升级不丢数据。
;
; 为什么不去改写内层那份 DeployFix.vbs：install.json 逐文件记 sha256，改了它 `status` 会报
;   「有 1 个文件与安装时不一致（用户改过？）」（src/internal/install/client.go:1194）。铺**新文件**
;   不在清单里，changed_count 保持 0。
;
; 构建：bash src/scripts/build-inno.sh --variant jiuwen 1.0.0（产物落 dist/gobuild/）
; 载荷目录约定：dist/gobuild/payload/{DeployFix-Setup.exe, deployfix.ico, deployfix-engine.zip}

; 载荷目录（命令行 `/DPayloadDir=<dir>` 传；默认相对本文件所在的 payload/）
#ifndef PayloadDir
  #define PayloadDir "payload"
#endif

#ifndef AppVersion
  #define AppVersion "1.0.0"
#endif
#define AppName "deployfix-jiuwen"
#define AppPublisher "DeployFix Project"

[Setup]
; AppId 与普通版**必须不同**（决定「应用和功能」里哪一版覆盖哪一版）：两版并存、各卸各的。
; 这个值从第一版参赛版起就没变过（本机已装那条 ARP = {3A7E1C94-…}_is1 即它）。
AppId={{3A7E1C94-2D58-4B61-8F03-5C9E2B7A4D18}
AppName={#AppName}
AppVersion={#AppVersion}
AppVerName={#AppName} {#AppVersion}
AppPublisher={#AppPublisher}
DefaultDirName={localappdata}\DeployFix-Jiuwen
DefaultGroupName=deployfix-jiuwen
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
; （覆盖安装时它 RemoveAll(root)）。目录名与普通版不同 ⇒ 两版互不覆盖卸载器。
UninstallFilesDir={localappdata}\DeployFixInnoJiuwen
Compression=lzma2/max
SolidCompression=yes
OutputBaseFilename=deployfix-jiuwen-windows-x86_64-{#AppVersion}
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
Name: "openafter"; Description: "安装完成后打开 deployfix-jiuwen"; GroupDescription: "安装完成后:"; Flags: checkedonce
Name: "dockeryes"; Description: "启动 Docker 并等它就绪（容器化部署需要）"; GroupDescription: "容器环境:"; Flags: unchecked

[Files]
; 载荷只有一件：编好真载荷的 DeployFix-Setup.exe（client zip + engine zip 都在它肚子里）。
; dontcopy = 交给 [Code] 在 PrepareToInstall 里摊到 {tmp}（不是安装到 {app}）。
Source: "{#PayloadDir}\DeployFix-Setup.exe"; Flags: dontcopy
Source: "{#PayloadDir}\deployfix.ico"; Flags: dontcopy
; 引擎分发包：摊到内层 Setup.exe 旁边，内层安装器才找得到它、才会铺到 <安装根>\engine.zip。
; dontcopy 的文件名在 {tmp} 是**原名**，所以这里必须是 deployfix-engine.zip（内层的认法之一）。
Source: "{#PayloadDir}\deployfix-engine.zip"; Flags: dontcopy
; 参赛版的两件启动器：这是**唯一**的功能差异。
; 它们装到 {app} 的**根**上，且不在内层 install.json 的清单里 ⇒ 内层的 `status` 不会把它们
; 算成「被用户改过」（changed_count 保持 0）。
Source: "variant\DeployFix-Jiuwen.vbs"; DestDir: "{app}"
Source: "variant\DeployFix-Jiuwen.cmd"; DestDir: "{app}"
; Self-contained Python/openJiuwen runtime. The inner installer has already
; populated {app}\app\DeployFix in PrepareToInstall; these files are copied
; afterwards and are intentionally outside its install.json manifest.
Source: "{#PayloadDir}\jiuwen\*"; DestDir: "{app}\app\DeployFix\jiuwen"; \
  Flags: ignoreversion recursesubdirs createallsubdirs
; 内层安装的引导脚本（给内层进程单独设 DEPLOYFIX_HOME，见文件头注释）。摊到 {tmp} 用。
Source: "variant\DeployFix-Jiuwen-Setup.cmd"; Flags: dontcopy

[Icons]
; 开始菜单/桌面都指向**参赛版**启动器（设好 DEPLOYFIX_HOME 的那一份），双击不闪黑框。
Name: "{group}\deployfix-jiuwen"; Filename: "{sys}\wscript.exe"; Parameters: """{app}\DeployFix-Jiuwen.vbs"""; WorkingDir: "{app}"; IconFilename: "{app}\app\DeployFix\DeployFix.exe"; Comment: "部署托底 · 排障 · openJiuwen 沙箱 DEMO"
Name: "{group}\卸载 deployfix-jiuwen"; Filename: "{uninstallexe}"
Name: "{autodesktop}\deployfix-jiuwen"; Filename: "{sys}\wscript.exe"; Parameters: """{app}\DeployFix-Jiuwen.vbs"""; WorkingDir: "{app}"; IconFilename: "{app}\app\DeployFix\DeployFix.exe"; Tasks: desktopicon

[Run]
; 装完自动打开（勾了才有，且只在装成功时跑）。
Filename: "{sys}\wscript.exe"; Parameters: """{app}\DeployFix-Jiuwen.vbs"""; WorkingDir: "{app}"; Flags: nowait; Tasks: openafter; Check: InstalledOK

[UninstallRun]
; 卸载先交回内层实现（删 app/、内层启动器、install.json、旧 ARP 项）；出错不阻断。
Filename: "{app}\app\DeployFix\DeployFix.exe"; Parameters: "uninstall-client --root ""{app}"""; Flags: runhidden waituntilterminated; RunOnceId: "DeployFixJiuwenUninstall"

[UninstallDelete]
Type: filesandordirs; Name: "{app}\app"
Type: files; Name: "{app}\DeployFix.vbs"
Type: files; Name: "{app}\DeployFix.cmd"
Type: files; Name: "{app}\DeployFix-Jiuwen.vbs"
Type: files; Name: "{app}\DeployFix-Jiuwen.cmd"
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

// 参赛版的入口是那份**引导脚本**（而不是 DeployFix-Setup.exe 本身）：它给内层进程设
// DEPLOYFIX_HOME，内层才会把 data_dir 记成隔离位置（uninstall --purge 因此删对地方）。
function InnerExe(): String;
begin
  Result := ExpandConstant('{tmp}\DeployFix-Jiuwen-Setup.cmd');
end;

// 内层安装的参数（与普通版逐字相同）：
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
  ExtractTemporaryFile('DeployFix-Jiuwen-Setup.cmd');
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
  Result := 'deployfix-jiuwen 没装成功（内层退出码 ' + IntToStr(Code) + '）。可以退回上一步换一个安装位置再试；' +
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
