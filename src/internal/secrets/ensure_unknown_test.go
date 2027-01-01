package secrets_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/secrets"
)

func TestEnsurePrivateKeyWithoutEvidenceIsNotSuccess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(path, []byte("KEY"), 0o600); err != nil {
		t.Fatalf("写私钥失败：%v", err)
	}
	env := secrets.Env{Windows: true, Goos: "windows"}
	env.Getenv = func(name string) string {
		switch name {
		case "USERDOMAIN":
			return "MYPC"
		case "USERNAME":
			return "22768"
		case "SYSTEMROOT":
			return "C:/Windows"
		}
		return ""
	}
	env.Run = func(argv []string, timeout time.Duration) (int, string, error) {
		return -1, "", errors.New("工具不可用")
	}

	result := secrets.EnsurePrivateKey(path, env)
	if ok, _ := result["ok"].(bool); ok {
		t.Fatalf("拿不到证据时不许说成功：%v", result)
	}
	changed, _ := result["changed"].(bool)
	if !changed {
		t.Fatalf("我们确实尝试过收紧（changed 应当如实说动手了）：%v", result)
	}
	message, _ := result["message"].(string)
	if !strings.Contains(message, "无法核验") {
		t.Fatalf("message 要写明无法核验（拿不到 icacls 输出）：%q", message)
	}
}
