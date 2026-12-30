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
;   所以参赛版另铺 DeployFix-Jiuwen.vbs（设 DEPLOYFIX_HOME=D:\DeployFix-Jiuwen-data），
;   快捷方式、装完自动打开、开始菜单与命令行入口都收敛到这套环境。
;
; 为什么数据根落在安装盘根目录（而不是上一版那样放在安装根里的 data\）：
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
; The self-contained openJiuwen runtime needs about 1.1 GB after extraction.
; Keep both the application and scratch data on the installer's drive. On this
; distribution that is D:; placing the setup elsewhere remains valid.
DefaultDirName={src}\..\DeployFix-Jiuwen
DirExistsWarning=no
; UsePreviousAppDir inherits only an exact previous install. This Inno
; installation has two pieces: PrepareToInstall runs the inner setup before
; Inno copies its files. If the inner setup is pointed at the previous {app}
; and Inno is not, Inno overwrites a newer runtime with the embedded ZIP.
UsePreviousAppDir=yes
DisableDirPage=no
DefaultGroupName=deployfix-jiuwen
DisableProgramGroupPage=yes
; Persist a setup log. Inno's support-file extraction follows TEMP/TMP and
; completes before this script can run, so the build instructions require
; pointing TEMP/TMP at the target drive for a low-space system volume.
SetupLogging=yes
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
Source: "variant\DeployFix-Jiuwen-Setup.cmd"; DestDir: "{app}"
; The runtime is embedded as one ZIP and unpacked directly into the selected
; install drive. This avoids Inno extracting thousands of Python files through
; the system-drive temporary directory first.
Source: "{#PayloadDir}\jiuwen\jiuwen-runtime.zip"; DestDir: "{app}\.runtime"; \
  Flags: ignoreversion deleteafterinstall
; 内层安装的引导脚本（给内层进程单独设 DEPLOYFIX_HOME，见文件头注释）。摊到 {tmp} 用。
Source: "variant\DeployFix-Jiuwen-Setup.cmd"; Flags: dontcopy
Source: "variant\DeployFix-Jiuwen.cmd"; Flags: dontcopy

[Icons]
; 开始菜单/桌面都指向**参赛版**启动器（设好 DEPLOYFIX_HOME 的那一份），双击不闪黑框。
Name: "{group}\deployfix-jiuwen"; Filename: "{sys}\wscript.exe"; Parameters: """{app}\DeployFix-Jiuwen.vbs"""; WorkingDir: "{app}"; IconFilename: "{app}\app\DeployFix\DeployFix.exe"; Comment: "部署托底 · 排障 · openJiuwen 沙箱 DEMO"
Name: "{group}\卸载 deployfix-jiuwen"; Filename: "{uninstallexe}"
Name: "{autodesktop}\妙手（DeployFix）参赛版"; Filename: "{sys}\wscript.exe"; Parameters: """{app}\DeployFix-Jiuwen.vbs"""; WorkingDir: "{app}"; IconFilename: "{app}\app\DeployFix\DeployFix.exe"; Tasks: desktopicon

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
Type: files; Name: "{app}\DeployFix-Jiuwen-Setup.cmd"
Type: files; Name: "{app}\launch-debug.log"
Type: files; Name: "{app}\README.txt"
Type: files; Name: "{app}\install.json"
Type: files; Name: "{app}\install.log"
Type: files; Name: "{app}\uninstall.cmd"
Type: files; Name: "{app}\engine.zip"
Type: filesandordirs; Name: "{app}\runtime.new"
Type: filesandordirs; Name: "{app}\app\DeployFix\jiuwen.old"
Type: dirifempty; Name: "{app}\.runtime"
Type: dirifempty; Name: "{app}"

[Code]
var
  // Invalid UTF-8 bytes select cmd's native code page for non-ASCII paths,
  // while keeping cmd's caret and percent metacharacters unambiguous.
  InvalidUtf8Bom: String;
  // Installed = 内层安装真的成功了：[Run] 的自动打开只在它为真时跑
  // （失败还弹一个应用窗口，是最容易被当成「装好了」的假象）。
  Installed: Boolean;
  // InnerLog 是内层安装的 stdout/stderr 落点（失败时把最后几行原样贴给用户）。
  InnerLog: String;
  // Keep the redirection path as a plain literal. It lives under {tmp}, so a
  // failed install never leaves bookkeeping files in the application root.
  InnerMarker: String;
  // RuntimeReady gates the launcher task: an installed client without its
  // openJiuwen sidecar would start but silently lose the four uploaded agents.
  RuntimeReady: Boolean;

function InstalledOK(): Boolean;
begin
  Result := Installed and RuntimeReady;
end;

function MoveLogReady(): Boolean;
var
  Text: AnsiString;
begin
  Result := FileExists(ExpandConstant('{app}\.runtime\activate.log')) and
    LoadStringFromFile(ExpandConstant('{app}\.runtime\activate.log'), Text) and
    (Trim(Text) = 'MOVE_OK');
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
  Marker: String;
  Lines: TArrayOfString;
  I, From, Total: Integer;
  Tail: String;
  CodeText: AnsiString;
begin
  Result := '';
  // The wrapper intentionally calls the setup executable beside it, rather
  // than delegating to the installed launcher. Both files must be extracted
  // into the same temporary directory.
  ExtractTemporaryFile('DeployFix-Setup.exe');
  ExtractTemporaryFile('DeployFix-Jiuwen-Setup.cmd');
  // 引擎分发包是可选的（构建时没给就没有这一份）：有就摊到内层 exe 旁边。
  ExtractTemporaryFile('deployfix-engine.zip');
  // Use a real log and exit marker. The inner Setup is a GUI-subsystem
  // executable; returning the wrapper's initial exit code is not a completion
  // signal. The marker is written only after the Setup process exits.
  InnerLog := ExpandConstant('{tmp}\inner-install.log');
  InnerMarker := ExpandConstant('{tmp}\inner-install.exit');
  Marker := InnerMarker;
  ForceDirectories(ExpandConstant('{app}'));
  DeleteFile(Marker);
  // Quote each redirect explicitly. Without `1>` cmd can interpret the & as
  // part of the preceding string and leave an unexpanded %ERRORLEVEL% marker.
  Cmd := '/d /s /c ""' + InnerExe() + '" ' + InnerParams() +
    ' 1> "' + InnerLog + '" 2>&1 & call echo %^errorlevel% 1> "' +
    InnerMarker + '""';
  Log('运行内层安装：' + InnerExe() + ' ' + InnerParams());
  if not Exec(ExpandConstant('{cmd}'), Cmd, '', SW_HIDE, ewWaitUntilTerminated, Code) then
  begin
    Result := '起不了内层安装程序（' + InnerExe() + '）：这个安装包不完整。';
    exit;
  end;
  if not LoadStringFromFile(Marker, CodeText) then
  begin
    Result := '内层安装没有写出完成标记：无法确认安装是否完成。';
    exit;
  end;
  Code := StrToIntDef(Trim(CodeText), -1);
  Log('内层安装退出码：' + IntToStr(Code));
  if Code = 0 then
  begin
    DeleteFile(InnerLog);
    DeleteFile(Marker);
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
  InvalidUtf8Bom := #$EF + #$BF + #$BD;
  Result := RunInner();
end;

// Some extraction helpers keep the staging directory as their current
// directory after they exit. A rename then fails with a sharing violation
// until that cwd moves. Start a short-lived process from the system directory
// with no inherited handles, so Windows has a safe, known cwd to release it.
procedure ReleaseStagingDirectory();
var
  Code: Integer;
begin
  if not Exec(ExpandConstant('{cmd}'), '/d /c exit 0',
    ExpandConstant('{sys}'), SW_HIDE, ewWaitUntilTerminated, Code) then
    Log('无法释放运行时暂存目录的临时句柄。')
  else
    Log('运行时暂存目录句柄释放退出码：' + IntToStr(Code));
end;

function MoveDirectory(Source, Dest: String): String;
var
  ResultCode: Integer;
  ScriptPath: String;
  CmdPath: String;
  Script: String;
  Command: String;
begin
  Result := '';
  // Keep the paths out of a shell command line entirely. A tiny CMD
  // launcher gives PowerShell the three arguments as process environment
  // variables, including any spaces in the chosen installation directory.
  ReleaseStagingDirectory();
  ScriptPath := ExpandConstant('{tmp}\deployfix-move-runtime.ps1');
  CmdPath := ExpandConstant('{tmp}\deployfix-move-runtime.cmd');
  Script :=
    '$ErrorActionPreference = ''Stop''' + #13#10 +
    '$Source = $env:DEPLOYFIX_MOVE_SOURCE' + #13#10 +
    '$Dest = $env:DEPLOYFIX_MOVE_DEST' + #13#10 +
    '$Log = $env:DEPLOYFIX_MOVE_LOG' + #13#10 +
    'try {' + #13#10 +
    '  $lastError = $null' + #13#10 +
    '  for ($attempt = 1; $attempt -le 20; $attempt++) {' + #13#10 +
    '    try {' + #13#10 +
    '      [IO.Directory]::Move($Source, $Dest)' + #13#10 +
    '      $lastError = $null' + #13#10 +
    '      break' + #13#10 +
    '    } catch {' + #13#10 +
    '      $lastError = $_' + #13#10 +
    '      Start-Sleep -Milliseconds 250' + #13#10 +
    '    }' + #13#10 +
    '  }' + #13#10 +
    '  if ($lastError) { throw $lastError }' + #13#10 +
    '  [IO.File]::WriteAllText($Log, ''MOVE_OK'', [Text.Encoding]::UTF8)' + #13#10 +
    '} catch {' + #13#10 +
    '  [IO.File]::WriteAllText($Log, $_.Exception.ToString(), [Text.Encoding]::UTF8)' + #13#10 +
    '  exit 1' + #13#10 +
    '}' + #13#10;
  Command :=
    '@echo off' + #13#10 +
    'set "DEPLOYFIX_MOVE_SOURCE=' + Source + '"' + #13#10 +
    'set "DEPLOYFIX_MOVE_DEST=' + Dest + '"' + #13#10 +
    'set "DEPLOYFIX_MOVE_LOG=' + ExpandConstant('{app}\.runtime\activate.log') + '"' + #13#10 +
    '"' + ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe') +
      '" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "' + ScriptPath + '"' + #13#10;
  // The marker is validated as exactly MOVE_OK, so no UTF-8 BOM is allowed.
  if not SaveStringToFile(ScriptPath, InvalidUtf8Bom + Script, False) then
  begin
    Result := '无法写入运行时启用脚本。';
    exit;
  end;
  if not SaveStringToFile(CmdPath, Command, False) then
  begin
    Result := '无法写入运行时启用命令。';
    exit;
  end;
  if not Exec(CmdPath, '', '', SW_HIDE, ewWaitUntilTerminated, ResultCode) then
  begin
    Result := '无法启动运行时启用程序。';
    exit;
  end;
  if ResultCode <> 0 then
    Result := '无法启用新的 openJiuwen 运行时（请关闭正在运行的妙手后重试）。';
end;

// Extract into a fresh sibling tree, validate it, and only then replace the
// runtime. A failed extraction must not leave a half-populated installation.
// .NET's one-call extraction is much faster than enumerating each ZIP entry.
function ExtractRuntime(): String;
var
  Code: Integer;
  Params: String;
  RuntimeRoot: String;
  StagedRuntime: String;
  ReplacedRuntime: String;
  DestinationExisted: Boolean;
begin
  Result := '';
  RuntimeRoot := ExpandConstant('{app}\app\DeployFix\jiuwen');
  StagedRuntime := ExpandConstant('{app}\runtime.new');
  ReplacedRuntime := ExpandConstant('{app}\app\DeployFix\jiuwen.old');
  DelTree(StagedRuntime, True, True, True);
  DelTree(ReplacedRuntime, True, True, True);
  ForceDirectories(ExpandConstant('{app}\.runtime'));
  Params := '-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command ' +
    '"$ErrorActionPreference = ''Stop''; ' +
    'Add-Type -AssemblyName System.IO.Compression.FileSystem; ' +
    '[IO.Compression.ZipFile]::ExtractToDirectory(' +
    '''' + ExpandConstant('{app}\.runtime\jiuwen-runtime.zip') + '''' + ', ' +
    '''' + StagedRuntime + '''' + ', [Text.Encoding]::UTF8)"';
  if not Exec(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'),
    Params, '', SW_HIDE, ewWaitUntilTerminated, Code) then
  begin
    Result := '无法启动内置运行时解压程序。';
    exit;
  end;
  if Code <> 0 then
  begin
    Result := '内置 openJiuwen 运行时解压失败（退出码 ' + IntToStr(Code) + '）。' +
      '请确认安装盘有至少 2 GB 可用空间后重试。';
    exit;
  end;
  if not FileExists(StagedRuntime + '\python\python.exe') or
     not FileExists(StagedRuntime + '\deployfix-mcp.exe') or
     not FileExists(StagedRuntime + '\ojw\__init__.py') then
  begin
    Result := '内置 openJiuwen 运行时解压不完整，缺少 Python 或 MCP 入口。';
    exit;
  end;
  ReleaseStagingDirectory();
  DestinationExisted := DirExists(RuntimeRoot);
  if DestinationExisted then
  begin
    if MoveDirectory(RuntimeRoot, ReplacedRuntime) <> '' then
    begin
      Result := '无法替换旧的 openJiuwen 运行时（请先关闭正在运行的妙手后重试）。';
      exit;
    end;
  end;
  Result := MoveDirectory(StagedRuntime, RuntimeRoot);
  if Result <> '' then
  begin
    if DestinationExisted and DirExists(ReplacedRuntime) then
      MoveDirectory(ReplacedRuntime, RuntimeRoot);
    exit;
  end;
  DelTree(ReplacedRuntime, True, True, True);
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
var
  RuntimeError: String;
begin
  if CurStep = ssPostInstall then
  begin
    // ssPostInstall can run more than once during an upgrade. Use the
    // persisted MOVE_OK marker, not in-memory or previous-version state.
    if not MoveLogReady() then
    begin
      RuntimeError := ExtractRuntime();
      if RuntimeError <> '' then
      begin
        if not WizardSilent then
          MsgBox(RuntimeError + #13#10 +
            '安装已中止；请确认安装盘剩余空间后重试。',
            mbError, MB_OK);
        Abort;
      end;
      RuntimeReady := True;
    end;
    RemoveLegacyArp();
  end;
end;
