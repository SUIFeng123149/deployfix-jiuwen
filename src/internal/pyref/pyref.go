package pyref

import (
	"os"
	"path/filepath"
	"testing"
)

// Root 是"能 import deployfix 的那一层"（即包含 `deployfix/` 包目录的父目录）。
const envVar = "DEPLOYFIX_REF"

func Dir(t *testing.T, repoRoot string) string {
	t.Helper()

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
