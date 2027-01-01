package intake

import (
	"strings"

	"deployfix/src/internal/netproxy"
	"deployfix/src/internal/secrets"
)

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
		if name := strings.TrimSpace(credText(table["env"])); name != "" && getenv != nil {
			if token := strings.TrimSpace(getenv(name)); token != "" {
				return netproxy.GitCredential{Username: username, Token: token}, true
			}
		}
		if ref := strings.TrimSpace(credText(table["ref"])); ref != "" {
			if token, ok := keychain.GetRef(ref, platform); ok && strings.TrimSpace(token) != "" {
				return netproxy.GitCredential{Username: username, Token: strings.TrimSpace(token)}, true
			}
		}
		return netproxy.GitCredential{}, false
	}
}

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
