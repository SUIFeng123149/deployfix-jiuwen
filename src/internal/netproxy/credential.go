package netproxy

import (
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
)

// DefaultGitUsername 没配用户名时的默认值：GitHub / GitLab 的 PAT 都认这个（GitHub 文档的
// `x-access-token`；GitLab 任意非空用户名都行）。
const DefaultGitUsername = "x-access-token"

type GitCredential struct {
	Username string
	Token    string
}

type CloneCredentialFor func(host string) (GitCredential, bool)

func HostOfURL(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return ""
	}
	parsed, err := url.Parse(text)
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

// SchemeOfURL 取 `http` / `https`（认不出回空串）。
func SchemeOfURL(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.HasPrefix(lower, "https://"):
		return "https"
	case strings.HasPrefix(lower, "http://"):
		return "http"
	}
	return ""
}

func basicAuthValue(cred GitCredential) string {
	user := strings.TrimSpace(cred.Username)
	if user == "" {
		user = DefaultGitUsername
	}
	return "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+cred.Token))
}

func withCredentialEnv(environ map[string]string, scheme, host string, cred GitCredential) (map[string]string, bool) {
	if host == "" || cred.Token == "" {
		return environ, false
	}
	if scheme == "" {
		scheme = "https"
	}
	count := 0
	if raw, exists := environ["GIT_CONFIG_COUNT"]; exists && strings.TrimSpace(raw) != "" {
		parsed, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || parsed < 0 {
			return environ, false
		}
		count = parsed
	}
	out := map[string]string{}
	for key, value := range environ {
		out[key] = value
	}
	index := strconv.Itoa(count)
	out["GIT_CONFIG_COUNT"] = strconv.Itoa(count + 1)
	out["GIT_CONFIG_KEY_"+index] = "http." + scheme + "://" + host + "/.extraheader"
	out["GIT_CONFIG_VALUE_"+index] = basicAuthValue(cred)
	return out, true
}
