// 命令 `deployfix-release-repo` —— apt 仓库工具（对应参考实现的
// `python -m deployfix.release_repo`）。
//
// 与 `cmd/deployfix-release` 同一族（**独立二进制**而不是冻结命令树里的一支，
// 理由逐条写在那边文件头）：参考实现里 `release_repo` 也是一条独立的模块入口
// （`deployfix/release_repo.py::main`）。
//
//	参考实现                                   · Go 侧
//	------------------------------------------ · ----------------------------------
//	`harden_streams()`                          → `ui.System(...)` + `ui.SafeWriter(...)`
//	`parser.parse_args(argv)`                   → 包内命令体 `release.RunMainRepo`
//	`raise SystemExit(main())`                  → `os.Exit(...)`
//
// 这个入口**不需要配置**（`build` / `inspect` 都只认命令行与磁盘上的索引），
// 所以不经过 `config` —— 参考实现那条路也没读配置。
//
// ⚠ 与 `deployfix-release` 一样**不补闸门缺省**：本命令写的是仓库目录
// （`DEPLOYFIX_RELEASE_ALLOW_WRITE`），是构建机工具，自动化必须显式开。
//
// 版本：由构建期 `-ldflags "-X main.version=<版本>"` 注入。这里**没有消费者**
// （`RunMainRepo` 不接受版本入参，参考实现那条路也不读 `__version__`）——
// 注入它是为了与另外几个入口保持同一个构建脚本形状，且 `--help` 之外将来若要
// 打版本行不用改构建脚本。
package main

import (
	"os"

	"deployfix/src/internal/release"
	"deployfix/src/internal/ui"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.85"`）。
var version = "0.0.0-dev"

func main() {
	_ = version
	deps := release.System(release.SystemOptions{GateEnv: os.Getenv})
	out := ui.SafeWriter(ui.System(ui.SystemOptions{Stdout: os.Stdout}), os.Stdout)
	os.Exit(release.RunMainRepo(deps, os.Args[1:], out))
}
