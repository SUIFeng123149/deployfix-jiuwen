package intake

import (
	"testing"

	"deployfix/src/internal/secrets"
)

// fakeCreds 假的凭据管理器（真后端只在原生 Windows 上可用，见 `secrets.Backend`）。
type fakeCreds struct{ values map[string]string }

func (f fakeCreds) Available() bool                        { return true }
func (f fakeCreds) UnavailableDetail() string              { return "" }
func (f fakeCreds) Write(service, account, s string) error { return nil }
func (f fakeCreds) Delete(service, account string) bool    { return false }
func (f fakeCreds) Read(service, account string) (string, bool) {
	value, ok := f.values[account]
	return value, ok
}

func TestGitCredentialFromReadsEnvAndRef(t *testing.T) {
	cfg := map[string]any{"git": map[string]any{"credentials": map[string]any{
		"GitHub.com": map[string]any{"env": "GH_TOKEN"},
		"gitee.com":  map[string]any{"username": "bot", "ref": "keychain:deployfix/git/gitee.com"},
	}}}
	getenv := func(name string) string {
		if name == "GH_TOKEN" {
			return "  ghp_env  "
		}
		return ""
	}
	keychain := secrets.KeychainEnv{Windows: true,
		Creds: fakeCreds{values: map[string]string{"git/gitee.com": "gitee-secret"}}}
	resolve := gitCredentialFrom(cfg, getenv, keychain, "windows")
	if resolve == nil {
		t.Fatal("配了 [git.credentials] 就不该返回 nil")
	}

	cred, ok := resolve("github.com")
	if !ok || cred.Token != "ghp_env" || cred.Username != "x-access-token" {
		t.Fatalf("环境变量那一档取错：%+v ok=%v", cred, ok)
	}
	cred, ok = resolve("gitee.com")
	if !ok || cred.Token != "gitee-secret" || cred.Username != "bot" {
		t.Fatalf("凭据库那一档取错：%+v ok=%v", cred, ok)
	}
	if _, ok := resolve("gitlab.com"); ok {
		t.Fatal("没配的 host 不该凭空给出凭据")
	}
}

func TestGitCredentialFromIsNilWhenNothingIsConfigured(t *testing.T) {
	if got := gitCredentialFrom(map[string]any{}, func(string) string { return "" },
		secrets.KeychainEnv{}, "linux"); got != nil {
		t.Fatal("没配就该是 nil —— 否则 CloneOptions.Credential 不再是零值")
	}
}

func TestGitCredentialFromDoesNotGuessWhenTheReferenceIsEmpty(t *testing.T) {
	cfg := map[string]any{"git": map[string]any{"credentials": map[string]any{
		"github.com": map[string]any{"env": "MISSING_ENV", "ref": "keychain:deployfix/git/github.com"},
	}}}
	resolve := gitCredentialFrom(cfg, func(string) string { return "" },
		secrets.KeychainEnv{Windows: true, Creds: fakeCreds{}}, "windows")
	if _, ok := resolve("github.com"); ok {
		t.Fatal("配了但取不到值 ⇒ 不算有凭据（不猜、不回落到交互提示）")
	}
}
