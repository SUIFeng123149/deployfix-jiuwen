package win

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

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
	OptJSON   = "json"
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

func ArgKeys() []string {
	return []string{OptSilent, OptUninstall, OptPurge, OptRoot, OptShortcut,
		OptJSON, OptDocker, OptYes, OptDryRun, OptConsole, OptGUI}
}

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

func DefaultRootFromEnv(deps Deps) string { return deps.Environ("DEPLOYFIX_SETUP_ROOT") }
