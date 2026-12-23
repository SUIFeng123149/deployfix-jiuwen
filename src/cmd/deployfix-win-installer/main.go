// 命令 `deployfix-win-installer` —— Windows 一键安装器 / winget 清单工具
// （对应参考实现的 `python -m deployfix.win_installer`）。
//
// # 为什么是一个独立二进制
//
// 与 `cmd/deployfix-release` 同一条理由（那边文件头逐条写了）：参考实现里它是
// `win_installer.py::main` 这条**独立的模块入口**，而 Go 侧的命令树是冻结契约
// （`internal/cli/tree_test.go` 断言根 `Subs` 恰好 32 / 参数总数恰好 214 /
// `help_top` 金标逐字节）⇒ 忠实接法是"一个 main 包对应一条 `-m` 入口"。
//
//	参考实现                                   · Go 侧
//	------------------------------------------ · ----------------------------------
//	`harden_streams()`                          → `ui.System(...)` + `ui.SafeWriter(...)`
//	`parser.parse_args(argv)`                   → 包内命令体 `win.RunMain`
//	  `manifest`                                → `WingetManifests` + `ValidateManifest`
//	  `build`                                   → **响亮回未迁移**（见下）
//	`raise SystemExit(main())`                  → `os.Exit(...)`
//
// # `build` 为什么在这个入口里回未迁移
//
// 参考实现的 `build` 会起 PyInstaller 把产物 zip 打成 `Setup.exe`。Go 版**没有打包器**
// （`internal/install/win/notmigrated.go` 的 `NotNeededModules` 逐条写了为什么：
// `go build` 出来的就是原生 exe，没有"把解释器塞进一个文件"这件事），发行链的安装器由
// `_scratch/build_setup_release.sh` 那条链编（Go 单文件、真载荷）。
// ⇒ 本入口把 `build` 挂成 `NotMigratedFor("win_installer.build_setup")` 的**响亮出口**，
// **不静默成功**：`win_installer.main` 这条登记正是靠"两个子命令都有真落点"才敢销账。
//
// ⚠ **不补闸门缺省**：本命令既可能被用户手敲、也可能被自动化调，
// 参考实现里**根本没有闸门这一族**（全树 grep 不到 `DEPLOYFIX_*_ALLOW_*`），
// 但 Go 侧的闸门是"给定的一层保险"。这里与 `cmd/deployfix-release` 同一条口径：
// 本命令是**构建机工具**，要真写盘请显式
// `DEPLOYFIX_INSTALL_ALLOW_WRITE=1`（落三份 YAML）；
// 要真起 `winget validate` 请显式 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1`。
// 这样"一个运行的原语都不许碰"这条自动化纪律不会被一条没注意到的入口破坏。
//
// 版本：由构建期 `-ldflags "-X main.version=<版本>"` 注入。**本入口目前没有消费者**
// （`win.RunMain` 的入参里没有版本），注入它是为了与另外几个入口保持同一个构建脚本形状。
package main

import (
	"os"

	"deployfix/src/internal/install/win"
	"deployfix/src/internal/ui"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.88"`）。
var version = "0.0.0-dev"

func main() {
	_ = version
	deps := win.System(win.SystemOptions{GateEnv: os.Getenv})
	out := ui.SafeWriter(ui.System(ui.SystemOptions{Stdout: os.Stdout}), os.Stdout)
	os.Exit(win.RunMain(deps, os.Args[1:], out))
}
