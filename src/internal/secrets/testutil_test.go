package secrets_test

import (
	"os"
	"path/filepath"
	"testing"
)

// 金标测试用到的文件操作（薄封装，便于在用例里断言"真权限"）。

func mkdir(path string) error { return os.MkdirAll(path, 0o777) }

func writeText(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatalf("建目录失败 %s：%v", path, err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写文件失败 %s：%v", path, err)
	}
}

func readText(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

func chmod(t *testing.T, path string, mode int) {
	t.Helper()
	if err := os.Chmod(path, os.FileMode(mode)); err != nil {
		t.Fatalf("chmod 失败 %s：%v", path, err)
	}
}

func statFile(path string) (os.FileInfo, error) { return os.Stat(path) }
