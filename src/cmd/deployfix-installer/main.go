// 命令 `deployfix-installer` —— 免管理员引擎安装器（对应参考实现的
// `python -m deployfix.installer`）。
//
// # 为什么是一个独立二进制
//
// 与 `cmd/deployfix-release` 同一条理由（那边文件头逐条写了）：参考实现里它是
// `installer.py::main` 这条**独立的模块入口**，而 Go 侧的命令树是冻结契约
// （`internal/cli/tree_test.go` 断言根 `Subs` 恰好 32 / 参数总数恰好 214 /
// `help_top` 金标逐字节）⇒ 忠实接法是"一个 main 包对应一条 `-m` 入口"。
//
//	参考实现                                   · Go 侧
//	------------------------------------------ · ----------------------------------
//	`harden_streams()`                          → `ui.System(...)` + `ui.SafeWriter(...)`
//	`parser.parse_args(argv)`                   → 包内命令体 `install.RunEngineMain`
//	  `install` / `verify` / `status` / `uninstall`
//	`args.root or None`                         → 包内命令体已经这样处理（空串 ⇒ 平台缺省根）
//	`raise SystemExit(main())`                  → `os.Exit(...)`
//
// ⚠ **不补闸门缺省**：本命令既可能被用户手敲、也可能被自动化调，
// 参考实现里**根本没有闸门这一族**（全树 grep 不到 `DEPLOYFIX_*_ALLOW_*`），
// 但 Go 侧的闸门是"给定的一层保险"。这里的选择与 `cmd/deployfix-client` 的
// `productGateExclusions()` 同一条口径：**装到用户目录**这一步由
// `cmd/deployfix-setup`（产品安装向导，那条路会补缺省）负责；
// 本命令是**同一份命令体的裸入口**，要真装请显式
// `DEPLOYFIX_INSTALL_ALLOW_WRITE=1`（写盘）/ `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1`（起子进程）。
// 这样"一个运行的原语都不许碰"这条自动化纪律不会被一条没注意到的入口破坏。
//
// 版本：由构建期 `-ldflags "-X main.version=<版本>"` 注入。**本入口目前没有消费者**
// （`install.RunEngineMain` 的入参里没有版本），注入它是为了与另外几个入口保持
// 同一个构建脚本形状。
package main

import (
	"os"

	"deployfix/src/internal/install"
	"deployfix/src/internal/ui"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.85"`）。
var version = "0.0.0-dev"

func main() {
	_ = version
	deps := install.System(install.SystemOptions{GateEnv: os.Getenv})
	out := ui.SafeWriter(ui.System(ui.SystemOptions{Stdout: os.Stdout}), os.Stdout)
	os.Exit(install.RunEngineMain(deps, os.Args[1:], out))
}
