package intake

import (
	"strings"

	"deployfix/src/internal/netproxy"
	"deployfix/src/internal/secrets"
)

// ── 克隆凭据的**引用**从哪来（v0.56.147 / P4 第二步）────────────────────────
//
// 形状照 `internal/connections` 那一套：配置里只存**引用**，真值在 OS 凭据库；
// 或者在配置里写「值在哪个环境变量里」。两种都不落盘明文 —— `D41`/`D47`。
//
// ```toml
// [git.credentials."github.com"]
// username = "x-access-token"                     # 可省，默认就是它
// ref = "keychain:deployfix/git/github.com"       # 方式一：OS 凭据库
// # env = "GITHUB_TOKEN"                          # 方式二：环境变量
// ```
//
// **不认识的 host 一律不配**（不猜、不回落到「问用户要账号密码」）——
// `GIT_TERMINAL_PROMPT=0` 那条保证它不会挂在那里等人输入。

// gitCredentialFrom 造一个按 host 取凭据的解析器（`nil` 值等价于没配）。
//
// `getenv` / `keychain` 都是注入点：测试里给假件，生产给 `os.Getenv` 与
// `secrets.SystemKeychain()`。
func gitCredentialFrom(cfg map[string]any, getenv func(string) string,
	keychain secrets.KeychainEnv, platform string) netproxy.CloneCredentialFor {
	entries := gitCredentialEntries(cfg)
	if len(entries) == 0 {
		return nil
	}
	return func(host string) (netproxy.GitCredential, bool) {
		table, found := entries[strings.ToLower(strings.TrimSpace(host))]
		if !found {
			return netproxy.GitCredential{}, false
		}
		username := strings.TrimSpace(credText(table["username"]))
		if username == "" {
			username = netproxy.DefaultGitUsername
		}
		// ① 环境变量：最直白的一档（CI / 一次性），值不落盘。
		if name := strings.TrimSpace(credText(table["env"])); name != "" && getenv != nil {
			if token := strings.TrimSpace(getenv(name)); token != "" {
				return netproxy.GitCredential{Username: username, Token: token}, true
			}
		}
		// ② 凭据库：配置里只有 `keychain:deployfix/git/<host>` 这样的引用。
		if ref := strings.TrimSpace(credText(table["ref"])); ref != "" {
			if token, ok := keychain.GetRef(ref, platform); ok && strings.TrimSpace(token) != "" {
				return netproxy.GitCredential{Username: username, Token: strings.TrimSpace(token)}, true
			}
		}
		// 配了但取不到值：**不视为有凭据**，也不猜 —— 让 `clone` 照常失败，
		// 再由 v0.56.144 的「认得出 + 指得清」把话说明白。
		return netproxy.GitCredential{}, false
	}
}

// gitCredentialEntries 把 `[git.credentials]` 摊平成 host → 表（键统一小写）。
func gitCredentialEntries(cfg map[string]any) map[string]map[string]any {
	gitTable, _ := dictOf(cfg["git"])
	if gitTable == nil {
		return nil
	}
	creds, _ := dictOf(gitTable["credentials"])
	if len(creds) == 0 {
		return nil
	}
	out := make(map[string]map[string]any, len(creds))
	for key, value := range creds {
		table, ok := dictOf(value)
		if !ok {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(key))] = table
	}
	return out
}

// credText 把配置里的标量读成字符串（不是标量就给空串）。
func credText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}
