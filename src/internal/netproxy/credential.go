package netproxy

import (
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
)

// ── 克隆凭据（v0.56.147 / `CURRENT.md` 产品能力审查 P4 第二步）────────────────
//
// 目标只有一条：**私有仓库能拉下来**，而令牌既不出现在 argv（`ps` 一眼看见），
// 也不出现在我们打印的任何一句话里。做法是 git 自己的 `GIT_CONFIG_*` 环境变量通道：
//
//	GIT_CONFIG_COUNT=1
//	GIT_CONFIG_KEY_0=http.https://github.com/.extraheader
//	GIT_CONFIG_VALUE_0=Authorization: Basic <base64(user:token)>
//
// 为什么是 `extraheader` 而不是把令牌拼进 URL：URL 会进 `ps`、进 `.git/config` 的
// remote、进 `git reflog` 的失败记录；env 只活在这个子进程里（同用户可读 `/proc/<pid>/environ`，
// 但那是「已经能读你内存」的人）。为什么不是 `-c http.extraheader=…`：那是 **argv**。
//
// **凭据值只在这一层经过**：`GitCredential` 由调用方（`intake.systemClone`）从配置/凭据库
// 取出来传进来，本包不认识配置、不认识钥匙串。

// DefaultGitUsername 没配用户名时的默认值：GitHub / GitLab 的 PAT 都认这个（GitHub 文档的
// `x-access-token`；GitLab 任意非空用户名都行）。
const DefaultGitUsername = "x-access-token"

// GitCredential 一条仓库凭据的**值**（不是引用）。
type GitCredential struct {
	Username string
	Token    string
}

// CloneCredentialFor 按 host 取凭据（`nil` = 没配，走老路）。
//
// 返回 false 就什么都不注入 —— **不猜、不回落到账号密码提示**（`GIT_TERMINAL_PROMPT=0`
// 仍然保证它不会挂在那里等人输入）。
type CloneCredentialFor func(host string) (GitCredential, bool)

// HostOfURL 从仓库地址里取 https/http 的 host（小写）；SSH 形态返回空串。
//
// SSH 形态（`git@github.com:o/r.git`、`ssh://…`）**故意不认**：那条路走的是密钥，
// 塞一个 HTTPS 令牌进去没有任何作用，反而会把「私钥没配好」的真原因盖住。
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

// basicAuthValue `Authorization: Basic …` 的头值（用户名空 → 用默认名）。
func basicAuthValue(cred GitCredential) string {
	user := strings.TrimSpace(cred.Username)
	if user == "" {
		user = DefaultGitUsername
	}
	return "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+cred.Token))
}

// withCredentialEnv 把一条凭据追加进子进程 env（`GIT_CONFIG_*`）。
//
// 用户自己已经设了 `GIT_CONFIG_COUNT` 时**接着往后编号**（git 要求 0..count-1 连续），
// 编号读不出来就**不注入**并返回 false —— 与其把用户的 git 配置搞乱，不如老实报「没配上」。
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
