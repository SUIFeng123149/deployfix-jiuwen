package goldentest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyref"
)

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

func PyRefDir(t *testing.T) string {
	t.Helper()
	return pyref.Dir(t, filepath.Dir(golden.Root()))
}
