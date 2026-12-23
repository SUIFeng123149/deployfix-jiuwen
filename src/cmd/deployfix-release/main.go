// 命令 `deployfix-release` —— 发布工具（对应参考实现的
// `python -m deployfix.release`）。
//
// # 为什么是一个独立二进制，而不是 `deployfix release …` 子命令
//
// 参考实现里 `release` **从来不是** CLI 命令树的一支，它是一条独立的模块入口
// （`deployfix/release.py::main`，`if __name__ == "__main__": raise SystemExit(main())`）。
// 而 Go 侧的命令树（`internal/cli/tree.go` + `internal/cli/testdata/command_tree.json`）
// 是**冻结契约**：`tree_test.go` 断言根 `Subs` 恰好 32 个、参数总数恰好 214、
// `help_top` 金标的面板逐字节一致。往那棵树里塞一条参考实现没有的命令 =
// 改契约（每次重生成 dump 都会把它冲掉）⇒ 忠实接法是**一个 main 包对应一条
// `-m` 入口**：`cmd/deployfix-release` ←→ `python -m deployfix.release`。
//
// # 进程入口这一层做什么（对照参考实现 `main()` 的头几行）
//
//	参考实现                                   · Go 侧
//	------------------------------------------ · ----------------------------------
//	`harden_streams()`                          → `ui.System(...)` + `ui.SafeWriter(...)`
//	（中文 Windows 上 stdout 是 GBK：错误策略   （`SafeWriter` 在字节出门前过
//	  设 replace，符号降级交给 safe_print）       `ui.SafeText` 的三档降级链）
//	`parser.parse_args(argv)`                   → 包内命令体 `release.RunMain`
//	`load_config()`（`check` 那条路要）          → `resolveConfig`（折成 `*pyjson.Object`）
//	`raise SystemExit(main())`                  → `os.Exit(...)`
//
// ⚠ **不补闸门缺省**（`install.FillGateDefaults`）：本命令是**构建机工具**，
// 与 `cmd/deployfix-client` 那条"用户点了一下就等于同意"的产品通路相反 ——
// 构建机上的自动化必须自己显式开
// `DEPLOYFIX_RELEASE_ALLOW_WRITE` / `DEPLOYFIX_RELEASE_ALLOW_NETWORK`。
// 这一条与 `cmd/deployfix-client` 的 `productGateExclusions()` 是同一个决定
// （那里逐条排除 `packaging.EnvAllowWrite` / `installlinux.EnvAllow*`，理由就写着
// "构建机路径"）。
//
// 版本：由构建期 `-ldflags "-X main.version=<版本>"` 注入；缺省 `0.0.0-dev`
// （**不假装是某个真版本**）。它同时是 `release.MainOptions.PackageVersionString`
// —— 参考实现那里读的是 `deployfix.__version__`，而 Go 侧没有这个模块级事实源。
package main

import (
	"os"
	"strings"

	"deployfix/src/internal/config"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
	"deployfix/src/internal/ui"
)

// version 由构建期注入（`-ldflags "-X main.version=0.56.85"`）。
var version = "0.0.0-dev"

func main() {
	environ := map[string]string{}
	for _, entry := range os.Environ() {
		if index := strings.Index(entry, "="); index > 0 {
			environ[entry[:index]] = entry[index+1:]
		}
	}
	configFile := config.ConfigPathOf(environ)
	deps := release.System(release.SystemOptions{GateEnv: os.Getenv})
	out := ui.SafeWriter(ui.System(ui.SystemOptions{Stdout: os.Stdout}), os.Stdout)
	os.Exit(release.RunMain(deps, os.Args[1:], out, release.MainOptions{
		PackageVersionString: version,
		LoadConfig:           func() (*pyjson.Object, error) { return loadConfigObject(configFile) },
	}))
}

// loadConfigObject 把 `config.LoadConfig` 的 `map[string]any` 折成
// `*pyjson.Object`（`internal/release` 的配置读面收后者）。
//
// 这是**数据适配**，不是第二份配置实现：读文件 / 并与默认值深合并全在
// `internal/config` 里做完。`internal/cli` 有一份同形的 `objectOfMap`，但它在包内
// （`internal/cli` 的 Deps 拒绝 `cmd/` 直接调）⇒ 这里按同一形状折一遍（键序会丢，
// 而 `internal/release` 只看键值、没有用户可见输出按配置键序走）。
func loadConfigObject(configFile string) (*pyjson.Object, error) {
	table, err := config.LoadConfig(configFile)
	if err != nil {
		return nil, err
	}
	return objectOfMap(table), nil
}

func objectOfMap(table map[string]any) *pyjson.Object {
	object := pyjson.NewObject()
	for key, value := range table {
		object.Set(key, objectValueOf(value))
	}
	return object
}

func objectValueOf(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return objectOfMap(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, objectValueOf(item))
		}
		return out
	}
	return value
}
