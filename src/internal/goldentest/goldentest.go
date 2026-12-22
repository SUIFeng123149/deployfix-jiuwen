// Package goldentest 是**跨实现金标判据**的测试辅助（只被 `_test.go` 引用 ⇒ 不进任何产物）。
//
// 背景：Python 参考实现已归档出 `src/`（2026-10-07，见 `python-reference/README.md`）。
// 少数测试是**跨实现的数据合同**判据（"Go 写的表 Python 还读得回来"、"Python 写的库 Go 读得回来"、
// "这句话逐字来自当年那份 CLI 外壳"），它们需要参考实现才有意义。
//
// 纪律：参考实现不在时 **`t.Skip` 并打印解包命令** —— 让"这条判据这一轮没跑"在测试输出里看得见。
// **不许**静默通过，也**不许**降级成"只跟自己比"（那会造出恒绿判据，教训 225 那一族）。
package goldentest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyref"
)

// PyEnv 返回给子进程用的环境：**在继承的环境上**挂一个 `DEPLOYFIX_REF`，
// 让 `testdata/golden/**` 里那些脚本能找到按需解包出来的参考实现。
//
// 为什么必须显式传：`proc.RunText` 在 `Options.Env == nil` 时继承调用方环境 ——
// 而调用方（`go test`）自己**不一定**有 DEPLOYFIX_REF；不显式传就退化成
// "ModuleNotFoundError: No module named 'deployfix'"，看着像脚本坏了而不是环境缺件。
//
// 顺带把**仓库 venv 的 bin 目录**插到 PATH 最前：脚本里调的是裸 `python3`，
// 而系统 `python3` 没有参考实现依赖的那批包（pydantic / pyyaml …）。
// venv 存在就用它；不存在就保持原样（脚本会自己报错，不会静默）。
func PyEnv(ref string) []string {
	out := os.Environ()
	if ref != "" {
		out = append(out, "DEPLOYFIX_REF="+ref)
	}
	// ref 形如 <repo>/python-reference/current 或 <repo>/... ：venv 在仓库根。
	if venvBin, ok := repoVenvBin(ref); ok {
		out = setenv(out, "PATH", venvBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return out
}

// repoVenvBin 从参考实现目录往上找仓库根的 `.venv/bin`（找到且可执行才返回）。
func repoVenvBin(ref string) (string, bool) {
	if ref == "" {
		return "", false
	}
	dir := ref
	for i := 0; i < 4; i++ {
		bin := filepath.Join(dir, ".venv", "bin")
		if st, err := os.Stat(filepath.Join(bin, "python3")); err == nil && !st.IsDir() {
			return bin, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", false
}

// setenv 在"KEY=VALUE"切片里改/加一个键（保序、去重）。
func setenv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, prefix+value)
}

// PyRefDir 取参考实现目录（能 import `deployfix` 的那一层）；找不到就 `t.Skip`。
//
// 注意 `golden.Root()` 给的是 **Go 模块根**（`src/`），而参考实现查的是**仓库根**
// （模块根的上一级 = `deployfix/`）—— 两者差一级。
func PyRefDir(t *testing.T) string {
	t.Helper()
	return pyref.Dir(t, filepath.Dir(golden.Root()))
}
