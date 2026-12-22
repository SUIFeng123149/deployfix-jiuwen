package secrets_test

// ensure_unknown_test.go —— D4（v0.56.177）：**没有证据就不许说成功**。
//
// 现场：icacls 不可用（或拿不到输出）时 PrivateKeyIsLoose 回 known=false，
// 而 EnsurePrivateKey 收紧后复查时把 known 丢掉了 —— 报 ok:true / changed:true，
// 等于把「没查」报成「通过」（项目铁律明令禁止的那一档）。
//
// 造法：文件真实存在（否则会走「文件不存在」那一档），但 whoami / icacls 全部**起不来**
// （Env.Run 返回 error）⇒ PrivateKeyIsLoose 拿不到任何证据 ⇒ known=false。
// 整条路径都在 Windows 分支上跑，Linux 上同样可复现（不需要真 icacls）。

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
	// 每条命令都「起不来」：whoami 拿不到主体、icacls 拿不到输出 ⇒ known=false。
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
