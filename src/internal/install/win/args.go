package win

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// `win_setup.parse_args`（静默 / 交互参数）。
//
// **为什么不用 argparse**（参考实现的原话）：winget 会塞 `/S` 这种 MSI 风格开关，
// 而 argparse 会把 `/S` 当成一个位置参数直接报错。所以这一层是**手写的顺序扫描**，
// 认得的开关逐条列在下面 —— 这张表就是契约（`fn=parse_args_*` 逐条冻）。
//
// 两条容易被"顺手统一一下"改掉的语义（金标各有一条用例冻它）：
//
//  1. **`--root` / `--dir` 后面没跟值就整个忽略**（`index + 1 < len(argv)` 不成立时
//     连 `elif` 都不进）—— 不是"报错"，也不是"用空串覆盖"；
//  2. **`--root=<值>` 取的是原串**（`arg.split("=", 1)[1]` 用的是 `arg` 不是 `low`）
//     —— 所以 `--ROOT=C:\X` 认得出（前缀判小写），而值 `C:\X` **保持原样**。
const (
	// OptSilent 是 `-S` 档（winget 静默开关）。
	OptSilent = "silent"
	// OptUninstall 是卸载档。
	OptUninstall = "uninstall"
	// OptPurge 是 `--uninstall --purge`（连数据目录一起删）。
	OptPurge = "purge"
	// OptRoot 是安装根（`--root` / `--dir`，或 `DEPLOYFIX_SETUP_ROOT`）。
	OptRoot = "root"
	// OptShortcut 是"在桌面放快捷方式"。
	OptShortcut = "shortcut"
	// OptJSON 是"把结果写一份 JSON 到这里"。
	OptJSON = "json"
	// OptDocker 三档：`""`（不动）/ `"yes"`（启动）/ `"no"`（跳过）；
	// `"install"` 由向导那一层推导出来（没装 → 装完再启动）。
	OptDocker = "docker"
	// OptYes 是"不交互，用默认答案"。
	OptYes = "yes"
	// OptDryRun 是预演（一个字节都不落）。
	OptDryRun = "dry_run"
	// OptConsole 是"别走 GUI，走控制台"。
	OptConsole = "console"
	// OptGUI 是"一定要走 GUI"。
	OptGUI = "gui"
)

// ArgKeys 是 `parse_args` 返回的键（**顺序即契约**：参考实现是一个 dict 字面量，
// `--json` 出来的键序就是它）。
func ArgKeys() []string {
	return []string{OptSilent, OptUninstall, OptPurge, OptRoot, OptShortcut,
		OptJSON, OptDocker, OptYes, OptDryRun, OptConsole, OptGUI}
}

// ParseArgs 复刻 `win_setup.parse_args`（返回**保序**对象：11 个键、键序即契约）。
func ParseArgs(argv []string) *pyjson.Object {
	silent, uninstall, purge, shortcut, yes, dryRun, console, gui :=
		false, false, false, false, false, false, false, false
	root, jsonTarget, docker := "", "", ""

	index := 0
	for index < len(argv) {
		arg := argv[index]
		low := strings.ToLower(arg)
		switch {
		case low == "/s" || low == "--silent" || low == "-s" || low == "/silent" ||
			low == "/quiet" || low == "/qn":
			silent = true
		case low == "--uninstall" || low == "/uninstall" || low == "-u":
			uninstall = true
		case low == "--purge":
			purge = true
		case low == "--shortcut" || low == "/shortcut":
			shortcut = true
		case low == "--yes" || low == "-y" || low == "/y":
			yes = true
		case low == "--dry-run" || low == "--what-if" || low == "-n":
			dryRun = true
		case low == "--console" || low == "--cli" || low == "--no-gui":
			console = true
		case low == "--gui" || low == "--window":
			gui = true
		case low == "--with-docker" || low == "--docker":
			docker = "yes"
		case low == "--no-docker":
			docker = "no"
		case (low == "--root" || low == "--dir") && index+1 < len(argv):
			index++
			root = argv[index]
		case strings.HasPrefix(low, "--root=") || strings.HasPrefix(low, "--dir="):
			root = strings.SplitN(arg, "=", 2)[1]
		case low == "--json" && index+1 < len(argv):
			index++
			jsonTarget = argv[index]
		}
		index++
	}

	return pyjson.NewObjectFrom(
		pyjson.F(OptSilent, silent),
		pyjson.F(OptUninstall, uninstall),
		pyjson.F(OptPurge, purge),
		pyjson.F(OptRoot, root),
		pyjson.F(OptShortcut, shortcut),
		pyjson.F(OptJSON, jsonTarget),
		pyjson.F(OptDocker, docker),
		pyjson.F(OptYes, yes),
		pyjson.F(OptDryRun, dryRun),
		pyjson.F(OptConsole, console),
		pyjson.F(OptGUI, gui),
	)
}

// DefaultRootFromEnv 复刻 `win_setup.default_root_from_env`：`DEPLOYFIX_SETUP_ROOT`。
//
// 为什么需要它（参考实现的注释）：winget 场景下没法传 `--root` 给 exe 安装器
// （清单里只有 `InstallerSwitches`），所以留一条环境变量通道。
func DefaultRootFromEnv(deps Deps) string { return deps.Environ("DEPLOYFIX_SETUP_ROOT") }
