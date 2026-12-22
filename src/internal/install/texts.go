package install

import "strings"

// 这一份是**用户可见文本的单一事实来源**：启动器 / 卸载脚本 / README。
//
// 为什么单独一份（§10.4 第 133 条）：这些字符串会**落到用户的机器上**，而且
// `uninstall.sh` / `uninstall.cmd` 会被用户（或客户端壳）**直接执行** —— 改一个字
// 就是一个静默的功能漂移（v0.37.0 那个"假成功"的卸载就是这里写错了一行命令）。
// 金标 `constants` 那条用例把**模板原文**逐字冻住，另一批用例冻"填完之后的文件内容"。
//
// 三条纪律在正文里可查：
//
//	① **不写 PATH**：README 里只给可复制的命令（D4：提权 / 改环境只给命令，不代跑）；
//	② **不写注册表**：全文没有任何注册表操作，客户端 README 明说"不写注册表"；
//	③ **数据目录默认不动**：卸载脚本文案与 `--purge` 语义一致。

// ── engine installer（`installer.py`）──────────────────────────────────────

const engineLauncherSHTemplate = `#!/bin/sh
# DeployFix 入口（由 deployfix.installer 生成）：调用安装目录里的引擎
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
DEPLOYFIX_PYTHON="{runtime}" exec "$DIR/engine/engine" "$@"
`

const engineLauncherCMDtemplate = `@echo off
rem DeployFix 入口（由 deployfix.installer 生成）
setlocal
set "DIR=%~dp0"
set "DEPLOYFIX_PYTHON={runtime}"
call "%DIR%engine\engine.cmd" %*
exit /b %ERRORLEVEL%
`

const engineUninstallSHTemplate = `#!/bin/sh
# 卸载 DeployFix（删除安装目录；**不动**数据目录，除非加 --purge）
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
PY="{runtime}"
"$PY" -m deployfix.installer uninstall --root "$DIR" "$@"
`

const engineReadmeTemplate = `DeployFix（妙手）已安装
=====================

安装目录：{root}
运行时：  {runtime}
入口：    {launcher}（POSIX）/ DeployFix.cmd（Windows）

常用命令（进入安装目录后）：
  ./deployfix setup                 # 开箱向导：LLM → 容器后端 → 自检
  ./deployfix engine start          # 拉起引擎（客户端壳/浏览器 UI 用它）
  ./deployfix diag                  # 一键诊断包（出问题时导出这个）
  ./uninstall.sh                    # 卸载（保留数据目录）

数据目录（会话/知识库/配置）：默认 ~/.deployfix，**卸载不会删它**；要一起清掉用
  ./uninstall.sh --purge

没有写进 PATH（有意为之：改 PATH 是安装器最容易把用户机器搞坏的动作）。
想全局可用，自己执行（示例）：
  echo 'export PATH="{root}:$PATH"' >> ~/.bashrc     # bash
  setx PATH "%PATH%;{root}"                          # Windows（注意 setx 有长度限制）
`

// EngineLauncherSH 复刻 `_LAUNCHER_SH.format(runtime=…)`。
func EngineLauncherSH(runtime string) string {
	return strings.ReplaceAll(engineLauncherSHTemplate, "{runtime}", runtime)
}

// EngineLauncherCMD 复刻 `_LAUNCHER_CMD.format(runtime=…)`。
//
// **换行翻译在调用点做**：参考实现是 `write_text(..., newline="\r\n")`
// （Windows 的 `.cmd` 必须是 CRLF，否则 `cmd.exe` 会在某些行上出怪问题）。
func EngineLauncherCMD(runtime string) string {
	return strings.ReplaceAll(engineLauncherCMDtemplate, "{runtime}", runtime)
}

// EngineUninstallScript 复刻 `_uninstall_script(runtime)`：`_UNINSTALL_SH.replace("{runtime}", runtime)`。
func EngineUninstallScript(runtime string) string {
	return strings.ReplaceAll(engineUninstallSHTemplate, "{runtime}", runtime)
}

// engineUninstallSHGoTemplate 是 **Go 形态**的卸载脚本（第十七条轨道）。
//
// **有意差异（登记，理由在案）**：参考实现那一份跑的是
// `"$PY" -m deployfix.installer uninstall --root "$DIR"` —— 它借的是 **Python 模块入口**。
// Go 侧那条命令体（`install.RunEngineMain`）**还没接到命令树上**（`notmigrated.go` 已登记：
// 两个入口"包内可调用、CLI 未接线"）⇒ Go 包照抄那一行的话，卸载会**响亮回"未迁移"**，
// 也就是"装得上、卸不掉"。这一轨不让它变成死路：脚本自己做完那件**带安全闸门**的事 ——
//
//	① 没有 `install.json` 就拒绝（绝不删别人的目录 —— 与 `EngineUninstall` 同一条判据）；
//	② 删安装目录；③ **只有 `--purge`** 才动数据目录。
//
// 两处与安装器那一份的**已知差异**（都比它"窄"，不会多删东西）：
//   - 数据目录按 `DEPLOYFIX_HOME`（缺省 `~/.deployfix`）算，而安装器读的是 `install.json` 里记的
//     `data_dir`（用户改过 `DEPLOYFIX_HOME` 时两者会不同 —— 那种情况这一份**少删**，不会误删）；
//   - `--purge` 之外的参数一律忽略（安装器会交给 argparse 报用法）。
//
// **等 `engine-installer` 接到命令树上以后，这一份要换回"调安装器"的形状**（单一实现）。
const engineUninstallSHGoTemplate = `#!/bin/sh
# 卸载 DeployFix 引擎（删除安装目录；**不动**数据目录，除非加 --purge）
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
if [ ! -f "$DIR/install.json" ]; then
  echo "不是一个安装目录（没有 install.json）：$DIR" >&2
  exit 2
fi
case " $* " in
  *" --purge "*)
    : "${DEPLOYFIX_HOME:=$HOME/.deployfix}"
    echo "清数据目录：$DEPLOYFIX_HOME"
    rm -rf "$DEPLOYFIX_HOME"
    ;;
esac
rm -rf "$DIR"
echo "已卸载：$DIR（数据目录保留，除非用了 --purge）"
`

// EngineUninstallScriptGo 是 Go 形态的卸载脚本（模板里没有占位符：它按自己的路径定位安装目录）。
func EngineUninstallScriptGo() string { return engineUninstallSHGoTemplate }

// engineLauncherSHGoTemplate / engineLauncherCMDGoTemplate 是 **Go 形态**的启动器。
//
// **为什么需要单独两份**（有意差异，理由一手实测）：参考实现那两份写死了
// `"$DIR/engine/engine"` / `"%DIR%engine\engine.cmd"` —— 也就是"包里那个入口叫 `engine`"。
// 而 Go 形态那份二进制**必须**叫 `DeployFix`：`internal/engine/lifecycle.go` 的 **pid 复用防护**
// 要求目标进程的 cmdline 里含 `deployfix`（大小写不敏感），否则 `engine stop` 会回
//
//	pid N（…/engine/engine engine serve …）不是 DeployFix 引擎，拒绝终止（可能是 pid 复用）
//
// —— 一手实测：把二进制命名成 `engine` 时**装上就停不掉**（`acceptance/67` ④ 抓到的）。
// 改名之后那两个模板里的路径也不对了，所以 Go 形态自带两份（各 3 行，正文只差一个路径）。
const engineLauncherSHGoTemplate = `#!/bin/sh
# DeployFix 入口（由 deployfix.installer 生成）：调用安装目录里的引擎（Go 单文件）
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
exec "$DIR/engine/DeployFix" "$@"
`

const engineLauncherCMDGoTemplate = `@echo off
rem DeployFix 入口（由 deployfix.installer 生成）
setlocal
set "DIR=%~dp0"
call "%DIR%engine\DeployFix.exe" %*
exit /b %ERRORLEVEL%
`

// EngineLauncherSHGo 是 Go 形态的 POSIX 启动器正文。
func EngineLauncherSHGo() string { return engineLauncherSHGoTemplate }

// EngineLauncherCMDGo 是 Go 形态的 Windows 启动器正文（换行翻译在调用点做，与参考实现同形）。
func EngineLauncherCMDGo() string { return engineLauncherCMDGoTemplate }

// EngineReadme 复刻 `_install_readme(root, runtime)`。
func EngineReadme(root string, runtime string) string {
	text := strings.ReplaceAll(engineReadmeTemplate, "{root}", root)
	text = strings.ReplaceAll(text, "{runtime}", runtime)
	// 参考实现写的是 `{root / 'deployfix'}`（POSIX 入口路径），不是 root 本身。
	return strings.ReplaceAll(text, "{launcher}", joinPath(root, "deployfix"))
}

// ── client installer（`client_installer.py`）───────────────────────────────

const clientLauncherCMDtemplate = `@echo off
rem DeployFix launcher (generated by deployfix.client_installer)
setlocal
set "DIR=%~dp0"
"%DIR%app\{app_sub}\{exe_name}" %*
exit /b %ERRORLEVEL%
`

const clientLauncherSHTemplate = `#!/bin/sh
# DeployFix 启动器（由 deployfix.client_installer 生成）
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
exec "$DIR/app/{app_sub}/{exe_name}" "$@"
`

const clientLauncherVBStemplate = "' DeployFix launcher (hidden console window; generated by deployfix.client_installer)\n" +
	"Set shell = CreateObject(\"WScript.Shell\")\n" +
	"Set fso = CreateObject(\"Scripting.FileSystemObject\")\n" +
	"dir = fso.GetParentFolderName(WScript.ScriptFullName)\n" +
	"shell.CurrentDirectory = dir\n" +
	"q = Chr(34)\n" +
	"target = dir & \"\\app\\{app_sub}\\{exe_name}\"\n" +
	"shell.Run q & target & q, 1, False\n"

const clientUninstallSHTemplate = `#!/bin/sh
# DeployFix uninstaller (generated by deployfix.client_installer)
set -u
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
{runner}
rc=$?
# 现在 exe 已经退出（锁没了），脚本自己把剩下的收干净。
# 删掉自己所在目录没问题：sh 已经把脚本文件打开了（fd 仍然有效）。
rm -rf "$DIR"
exit $rc
`

const clientUninstallCMDtemplate = `@echo off
rem DeployFix uninstaller (generated by deployfix.client_installer).
rem NOTE: keep this file ASCII-only. cmd.exe reads .cmd files byte-by-byte in the OEM
rem code page (GBK on zh-CN), so UTF-8 Chinese comments turn into mojibake -- and a
rem mangled byte can land on a separator like & or |, which cmd then tries to run as a
rem command ("is not recognized as an internal or external command"). Seen on real
rem machines in v0.37.0; Chinese explanations live in the Python source instead.
rem
rem Why the temp-copy dance: this file lives in the very directory we are about to
rem delete. If cmd.exe still has lines to read from it afterwards, it prints
rem "The batch file cannot be found." and exits 1 even though uninstall succeeded.
rem So we copy ourselves to %TEMP%, run that copy (it outlives the directory), and the
rem copy does the actual work plus the final rd /s /q.
setlocal
set "DIR=%~dp0"
rem %~dp0 always ends with a backslash: --root "%DIR%" would become
rem --root "D:\Apps\DeployFix\" and the trailing \" escapes the quote, leaving a
rem stray quote in the argument (uninstall then reports "not installed"). Strip it.
if "%DIR:~-1%"=="\" set "DIR=%DIR:~0,-1%"
if not "%~1"=="--deployfix-temp-copy" (
  copy /y "%~f0" "%TEMP%\deployfix-uninstall.cmd" >nul 2>nul
  start "" cmd /c ""%TEMP%\deployfix-uninstall.cmd" --deployfix-temp-copy "%DIR%""
  exit /b 0
)
set "DIR=%~2"
{runner}
set "RC=%ERRORLEVEL%"
rd /s /q "%DIR%" >nul 2>nul
exit /b %RC%
`

const clientReadmeTemplate = `DeployFix（妙手）已安装
=====================

安装目录：{root}
程序：    {exe}
入口：    {entry_path} —— {entry}
数据目录：{data_dir}（配置/会话/知识库；卸载**不会**动它）

怎么用
------
1. 双击入口（或开始菜单快捷方式，如果安装时加了 --shortcut）；
2. 界面会自动打开（打不开会退到浏览器 / 直接打印地址）；
3. 桌面上的东西都是你的：本程序**不写注册表、不改 PATH、不装服务、不开机自启**。

卸载
----
运行 {uninstall_path}
（加 --purge 连数据目录一起删；不加则保留会话与知识库）。
`

// runnerFrozen / runnerSource 复刻那两条"谁来执行卸载"的路
// （v0.37.0 修的真 bug：冻结产物**完全忽略 `-m`**，所以旧写法"卸载成功"是假的）。
const (
	runnerFrozenTemplate = "{exe} uninstall-client --root {root} {extra}"
	runnerSourceTemplate = "{python} -m deployfix.client_installer uninstall --root {root} {extra}"
	cmdDirToken          = `"%DIR%"`
	shDirToken           = `"$DIR"`
)

// ClientLauncherCMD 复刻 `_LAUNCHER_CMD.format(app_sub=…, exe_name=…)`。
func ClientLauncherCMD(appSub string, exeName string) string {
	text := strings.ReplaceAll(clientLauncherCMDtemplate, "{app_sub}", appSub)
	return strings.ReplaceAll(text, "{exe_name}", exeName)
}

// ClientLauncherSH 复刻 `_LAUNCHER_SH.format(app_sub=…, exe_name=…)`。
func ClientLauncherSH(appSub string, exeName string) string {
	text := strings.ReplaceAll(clientLauncherSHTemplate, "{app_sub}", appSub)
	return strings.ReplaceAll(text, "{exe_name}", exeName)
}

// ClientLauncherVBS 复刻 `_LAUNCHER_VBS.format(app_sub=…, exe_name=…)`。
func ClientLauncherVBS(appSub string, exeName string) string {
	text := strings.ReplaceAll(clientLauncherVBStemplate, "{app_sub}", appSub)
	return strings.ReplaceAll(text, "{exe_name}", exeName)
}

// ClientUninstallScript 复刻 `_write_uninstall_script` 里"挑 runner → 填模板"那两步。
//
// `frozen` 与 `exe` 决定 runner（**冻结产物只能调装好的那个 exe 自己的命令**）；
// `windows` 决定用 `.cmd` 还是 `.sh` 模板与取目录的 token。
func ClientUninstallScript(windows bool, frozen bool, exe string, python string, target string) (string, string) {
	var runner string
	if frozen {
		runner = strings.ReplaceAll(runnerFrozenTemplate, "{exe}", `"`+exe+`"`)
	} else {
		runner = strings.ReplaceAll(runnerSourceTemplate, "{python}", `"`+python+`"`)
	}
	if windows {
		body := strings.ReplaceAll(runner, "{root}", cmdDirToken)
		body = strings.ReplaceAll(body, "{extra}", "%*")
		return "uninstall.cmd", strings.ReplaceAll(clientUninstallCMDtemplate, "{runner}", body)
	}
	body := strings.ReplaceAll(runner, "{root}", shDirToken)
	body = strings.ReplaceAll(body, "{extra}", `"$@"`)
	return "uninstall.sh", strings.ReplaceAll(clientUninstallSHTemplate, "{runner}", body)
}

// ClientReadme 复刻 `_readme(target, exe)`。
func ClientReadme(target string, exe string, dataDir string, windows bool) string {
	entry := "deployfix"
	entryPath := joinPath(target, "deployfix")
	if windows {
		entry = "DeployFix.vbs（双击，不闪黑窗）/ DeployFix.cmd（命令行）"
		entryPath = joinPath(target, "DeployFix.vbs")
	}
	uninstallName := "uninstall.sh"
	if windows {
		uninstallName = "uninstall.cmd"
	}
	text := strings.ReplaceAll(clientReadmeTemplate, "{root}", target)
	text = strings.ReplaceAll(text, "{exe}", exe)
	text = strings.ReplaceAll(text, "{entry_path}", entryPath)
	text = strings.ReplaceAll(text, "{entry}", entry)
	text = strings.ReplaceAll(text, "{data_dir}", dataDir)
	return strings.ReplaceAll(text, "{uninstall_path}", joinPath(target, uninstallName))
}

// readmeIsWindows 复刻 `_readme` 里那句**与 `isWindowsPlatform` 不同**的判定：
// `(sys.executable or "").lower().endswith((".exe",)) or os.name == "nt"`。
func readmeIsWindows(deps Deps) bool {
	return strings.HasSuffix(strings.ToLower(deps.Executable()), ".exe") || deps.OSName() == "nt"
}
