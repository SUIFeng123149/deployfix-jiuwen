// 命令 `deployfix-linux-package` —— Linux 发行形态（.deb / AppImage）打包入口
// （对应参考实现的 `python -m deployfix.linux_package`）。
//
// # 为什么是一个独立二进制
//
// 与 `cmd/deployfix-release` 同一条理由（那边文件头逐条写了）：参考实现里
// `linux_package` 是 `linux_package.py::main` 这条**独立的模块入口**
// （`if __name__ == "__main__": raise SystemExit(main())`），从来不是
// `deployfix` 命令树的一支；而 Go 侧的命令树是冻结契约
// （`internal/cli/tree_test.go` 断言根 `Subs` 恰好 32、参数总数恰好 214、
// `help_top` 金标面板逐字节一致）⇒ 忠实接法是"一个 main 包对应一条 `-m` 入口"。
//
//	参考实现                                   · Go 侧
//	------------------------------------------ · ----------------------------------
//	`harden_streams()`                          → `ui.System(...)` + `ui.SafeWriter(...)`
//	`parser.parse_args(argv)`                   → 包内命令体 `linux.RunMain`
//	  `build` / `appimage` / `inspect`
//	`raise SystemExit(main())`                  → `os.Exit(...)`
//
// ⚠ **不补闸门缺省**：本命令是**构建机工具**（与 `cmd/deployfix-client` 的
// `productGateExclusions()` 里逐条排除 `installlinux.EnvAllowNetwork` /
// `installlinux.EnvAllowWrite`、理由写着"构建机路径（Linux deb/AppImage 打包）"
// 是同一个决定）。要真打包请在构建机上显式开那两道：
// `DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK=1`（取 AppImage runtime）
// / `DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE=1`（落盘）+ `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1`
// （起 `dpkg-deb` / `mksquashfs`）。
//
// 版本：由构建期 `-ldflags "-X main.version=<版本>"` 注入。**本入口目前没有消费者**
// （`linux.RunMain` 的入参里没有版本，版本走产物里的 `client-bundle.json` 或
// `--version`），注入它是为了与另外几个入口保持同一个构建脚本形状。
package main

import (
	"os"

	installlinux "deployfix/src/internal/install/linux"
	"deployfix/src/internal/ui"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.85"`）。
var version = "0.0.0-dev"

func main() {
	_ = version
	deps := installlinux.System(installlinux.SystemOptions{GateEnv: os.Getenv})
	out := ui.SafeWriter(ui.System(ui.SystemOptions{Stdout: os.Stdout}), os.Stdout)
	os.Exit(installlinux.RunMain(deps, os.Args[1:], out))
}
