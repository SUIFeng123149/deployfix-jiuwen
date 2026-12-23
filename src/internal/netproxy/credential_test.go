package netproxy

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestHostOfURLReadsOnlyHTTPSHosts(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://github.com/o/r.git", "github.com"},
		{"http://Gitee.com/x/y", "gitee.com"},
		{"  https://GitLab.com/a/b  ", "gitlab.com"},
		{"git@github.com:owner/repo.git", ""},
		{"ssh://git@github.com/owner/repo.git", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := HostOfURL(c.in); got != c.want {
			t.Errorf("HostOfURL(%q) = %q（期望 %q）", c.in, got, c.want)
		}
	}
}

func TestWithCredentialEnvKeepsTheTokenInOneField(t *testing.T) {
	env := map[string]string{"PATH": "/usr/bin"}
	out, ok := withCredentialEnv(env, "https", "github.com", GitCredential{Token: "ghp_secret"})
	if !ok {
		t.Fatal("应当注入")
	}
	if out["GIT_CONFIG_COUNT"] != "1" {
		t.Fatalf("GIT_CONFIG_COUNT = %q", out["GIT_CONFIG_COUNT"])
	}
	if key := out["GIT_CONFIG_KEY_0"]; key != "http.https://github.com/.extraheader" {
		t.Fatalf("key = %q", key)
	}
	if got := decodeBasic(out["GIT_CONFIG_VALUE_0"]); got != DefaultGitUsername+":ghp_secret" {
		t.Fatalf("解出来的凭据 = %q", got)
	}
	// 老 env 一个字节都不许被改：注入是**另一份** map。
	if _, exists := env["GIT_CONFIG_COUNT"]; exists {
		t.Error("不该改调用方传进来的 env")
	}
	// 明文令牌一个字段里都不许有（只以 base64 形式坐在 GIT_CONFIG_VALUE_0 里）。
	for name, value := range out {
		if strings.Contains(value, "ghp_secret") {
			t.Fatalf("%s 里出现了明文令牌", name)
		}
	}
	carriers := 0
	for name, value := range out {
		if strings.Contains(strings.TrimPrefix(name, "GIT_CONFIG_"), "VALUE") && decodeBasic(value) != "" {
			carriers++
		}
	}
	if carriers != 1 {
		t.Fatalf("带凭据的字段有 %d 个（应当只有 GIT_CONFIG_VALUE_0）", carriers)
	}
}

func TestWithCredentialEnvAppendsToUserGitConfig(t *testing.T) {
	env := map[string]string{"GIT_CONFIG_COUNT": "2", "GIT_CONFIG_KEY_0": "user.name"}
	out, ok := withCredentialEnv(env, "https", "github.com", GitCredential{Username: "bot", Token: "t"})
	if !ok {
		t.Fatal("用户自己设了 GIT_CONFIG_COUNT 时应当接着往后编号")
	}
	if out["GIT_CONFIG_COUNT"] != "3" || out["GIT_CONFIG_KEY_2"] == "" {
		t.Fatalf("count=%q key2=%q", out["GIT_CONFIG_COUNT"], out["GIT_CONFIG_KEY_2"])
	}
	if decodeBasic(out["GIT_CONFIG_VALUE_2"]) != "bot:t" {
		t.Fatalf("value = %q", decodeBasic(out["GIT_CONFIG_VALUE_2"]))
	}
}

func TestWithCredentialEnvRefusesToGuessABrokenCount(t *testing.T) {
	env := map[string]string{"GIT_CONFIG_COUNT": "not-a-number"}
	if out, ok := withCredentialEnv(env, "https", "github.com", GitCredential{Token: "t"}); ok {
		t.Fatalf("编号读不出来时不该注入（拿到了 %v）", out["GIT_CONFIG_COUNT"])
	}
}

func TestWithCredentialEnvIgnoresEmptyToken(t *testing.T) {
	if _, ok := withCredentialEnv(map[string]string{}, "https", "github.com", GitCredential{}); ok {
		t.Fatal("没有令牌就什么都不该注入")
	}
}

// TestCloneSendsTheCredentialThroughTheChildEnvOnly 令牌**不进 argv**（`ps` 一眼看见的地方）。
func TestCloneSendsTheCredentialThroughTheChildEnvOnly(t *testing.T) {
	var argv []string
	var env map[string]string
	deps := Deps{
		Environ: func() map[string]string { return map[string]string{} },
		Runner: func(a []string, _ time.Duration, e map[string]string) (RunResult, error) {
			argv = a
			env = e
			return RunResult{Code: 0}, nil
		},
	}
	credential := func(host string) (GitCredential, bool) {
		if host != "github.com" {
			return GitCredential{}, false
		}
		return GitCredential{Token: "ghp_secret"}, true
	}
	result := deps.Clone("https://github.com/o/r.git", t.TempDir(), CloneOptions{Credential: credential})
	if !result.OK {
		t.Fatalf("克隆应当成功：%+v", result)
	}
	for _, item := range argv {
		if strings.Contains(item, "ghp_secret") {
			t.Fatalf("令牌出现在 argv 里：%q", item)
		}
	}
	if decodeBasic(env["GIT_CONFIG_VALUE_0"]) != DefaultGitUsername+":ghp_secret" {
		t.Fatalf("子进程 env 里没有凭据：%v", env)
	}
}

func TestCloneWithoutCredentialKeepsTheOldEnv(t *testing.T) {
	var env map[string]string
	deps := Deps{
		Environ: func() map[string]string { return map[string]string{"HOME": "/root"} },
		Runner: func(_ []string, _ time.Duration, e map[string]string) (RunResult, error) {
			env = e
			return RunResult{Code: 0}, nil
		},
	}
	if result := deps.Clone("https://github.com/o/r.git", t.TempDir(), CloneOptions{}); !result.OK {
		t.Fatalf("克隆应当成功：%+v", result)
	}
	if _, exists := env["GIT_CONFIG_COUNT"]; exists {
		t.Fatal("没配凭据时不该注入 GIT_CONFIG_COUNT（金标形状会变）")
	}
}

func decodeBasic(header string) string {
	const prefix = "Authorization: Basic "
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(header, prefix))
	if err != nil {
		return ""
	}
	return string(raw)
}
