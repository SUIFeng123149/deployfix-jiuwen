// Package pyref 在测试里回答一个问题：**Python 参考实现在不在。**
//
// 2026-10-07 起 Go 是唯一实现，Python 参考实现归档成
// `python-reference/deployfix-python-reference-src.tar.gz`（见 `python-reference/README.md`）。
// 少数测试是**跨实现的数据合同**判据（"Go 写的表 Python 还读得回来"、"Python 写的库 Go 读得回来"），
// 它们必须有参考实现才有意义。参考实现不在时**不许假装通过、也不许静默跳过**：
// 一律 `t.Skip` 并打印解包命令 —— 让"这条判据这一轮没跑"在测试输出里看得见。
//
// 本包只被 `_test.go` 引用（`go build ./...` 不会把它带进任何产物）。
package pyref

import (
	"os"
	"path/filepath"
	"testing"
)

// Root 是"能 import deployfix 的那一层"（即包含 `deployfix/` 包目录的父目录）。
const envVar = "DEPLOYFIX_REF"

// Dir 返回参考实现所在目录；找不到时 `t.Skip`（带可复制的解包命令）。
//
// repoRoot 是仓库根（Go 模块根的上一级，即 `deployfix/`）—— 由调用方给，
// 免得本包去猜（`internal/golden.Root()` 给的是**模块根** `src/`，两者差一级）。
func Dir(t *testing.T, repoRoot string) string {
	t.Helper()

	// 两种指向都认（同 `testdata/golden/_ref.py` 的口径）：
	//   · `<dir>`  —— 包含 `deployfix/` 包的那一层（**推荐**）
	//   · `<dir>/deployfix` —— 直接指到包目录本身（`extract.sh` 打印的就是这个）
	// 用户不必记住该给哪一层。
	if v := normalize(os.Getenv(envVar)); v != "" {
		return v
	}

	for _, cand := range []string{
		filepath.Join(repoRoot, "python-reference", "src"),
		filepath.Join(repoRoot, "extracted-python-reference", "deployfix"),
		"/tmp/deployfix-pyref-current/deployfix",
	} {
		if p := normalize(cand); p != "" {
			return p
		}
	}

	t.Skipf(
		"Python 参考实现不在（已归档，Go 是唯一实现，见 python-reference/README.md）—— "+
			"这条是**跨实现的数据合同**判据，需要参考实现才有意义。要跑它：\n"+
			"    bash python-reference/extract.sh /tmp/pyref\n"+
			"    export %s=/tmp/pyref\n"+
			"（%s 指到**包含 deployfix/ 的那一层**，或直接指到 deployfix/ 包目录也可以）",
		envVar, envVar)
	return ""
}

// SkipIfUnavailable 与 Dir 同义，只为让调用点的意图更直白。
func SkipIfUnavailable(t *testing.T, repoRoot string) string {
	t.Helper()
	return Dir(t, repoRoot)
}

// normalize 认两种指向，统一成"包含 deployfix/ 的那一层"；都不成立时返回 ""。
func normalize(dir string) string {
	if dir == "" {
		return ""
	}
	// 已经是对的那一层
	if hasPkg(dir) {
		return dir
	}
	// 直接指到包目录本身 ⇒ 退一级
	parent := filepath.Dir(dir)
	if filepath.Base(dir) == "deployfix" && hasPkg(parent) {
		return parent
	}
	return ""
}

func hasPkg(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "deployfix", "__init__.py"))
	return err == nil && !st.IsDir()
}
