// 命令 `deployfix-client-installer` —— 客户端安装 / 校验 / 卸载（对应参考实现的
// `python -m deployfix.client_installer`）。
//
// # 为什么是一个独立二进制
//
// 与 `cmd/deployfix-release` / `cmd/deployfix-installer` 同一条理由（那边文件头逐条
// 写了）：参考实现里它是 `client_installer.py::main` 这条**独立的模块入口**，
// 而 Go 侧的命令树是冻结契约（`internal/cli/tree_test.go` 断言根 `Subs` 恰好 32 /
// 参数总数恰好 214 / `help_top` 金标逐字节）⇒ 忠实接法是"一个 main 包对应一条
// `-m` 入口"。
//
//	参考实现                                   · Go 侧
//	------------------------------------------ · ----------------------------------
//	`harden_streams()`                          → `ui.System(...)` + `ui.SafeWriter(...)`
//	`parser.parse_args(argv)`                   → 包内命令体 `install.RunClientMain`
//	  `install` / `status` / `verify` / `uninstall`
//	`raise SystemExit(main())`                  → `os.Exit(...)`
//
// ⚠ **不补闸门缺省**：与 `cmd/deployfix-installer` 同一条口径（产品安装走
// `cmd/deployfix-setup`，那条路会补缺省；本入口是同一份命令体的裸入口）。
//
// ⚠ **`install --shortcut` 在 Windows 上仍然响亮回"未迁移"** —— 那是
// `internal/install` 的登记（`acceptance/43` ⑤.2 硬断言"不许假装建好了快捷方式"），
// 本入口**不改那个行为**。
//
// 版本：由构建期 `-ldflags "-X main.version=<版本>"` 注入。**本入口目前没有消费者**
// （`install.RunClientMain` 的入参里没有版本），注入它是为了与另外几个入口保持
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
	os.Exit(install.RunClientMain(deps, os.Args[1:], out))
}
