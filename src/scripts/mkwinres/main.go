// 命令 `mkwinres` —— 把 `assets/deployfix.ico` 重生成成两份 `.syso`（Windows 资源段）。
//
// # 什么时候要跑它
//
// **改了 `assets/deployfix.ico`**（或换了图标）就要重跑一次，否则：
//
//   - `internal/winres` 的 drift 守卫（`TestCommittedSYSOsMatchTheIcon`）当场红；
//   - 编出来的 exe 还用着旧图标（"图标不显示"那种缺陷的来源之一）。
//
// # 用法（**Go 模块根 = `src/`**）
//
//	cd src && go run ./scripts/mkwinres
//
// 两份产物（`go build` 按文件名里的 `_windows_amd64` 只在 Windows/amd64 目标上收它们）：
//
//	src/cmd/deployfix-client/rsrc_windows_amd64.syso   ← 客户端（含引擎包里的那两份二进制）
//	src/cmd/deployfix-setup/rsrc_windows_amd64.syso    ← 安装器
//
// 为什么不生成到 `dist/`：`.syso` 必须**在包目录里**才会被 `go build` 自动收集；而它是
// 生成物、内容只由 `.ico` 决定 ⇒ 提交进仓库（drift 守卫保证它不会与图标脱节）。
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"deployfix/src/internal/winres"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "✗ mkwinres:", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	ico, err := os.ReadFile(filepath.Join(root, "assets", "deployfix.ico"))
	if err != nil {
		return err
	}
	syso, err := winres.Generate(ico)
	if err != nil {
		return err
	}
	for _, pkg := range []string{"cmd/deployfix-client", "cmd/deployfix-setup"} {
		target := filepath.Join(root, pkg, "rsrc_windows_amd64.syso")
		if err := os.WriteFile(target, syso, 0o644); err != nil {
			return err
		}
		fmt.Printf("  -> %s（%d bytes，sha256 头 16 位见 drift 守卫）\n", target, len(syso))
	}
	fmt.Println("MKWINRES_DONE")
	return nil
}

// repoRoot 从当前工作目录往上找 `go.mod`（Go 模块根是 `src/`：
// `go run ./scripts/mkwinres` 的 cwd 就是那儿，但在别处调也可能 —— 找一次更省事）。
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("往上找不到 go.mod（当前 %s）", dir)
		}
		dir = parent
	}
}
