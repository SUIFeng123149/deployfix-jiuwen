package selfcheck

import "testing"

// TestRegistryAuthFailureOnlyTrustsTheRegistry 钉的是 2026-10-24 那次误判：
// 默认加速源回 401，产品说成「拉取超时（300s）」，用户照着换网络永远修不好。
// 判据只认注册表自己说的话，不去猜「慢」是不是「要登录」。
func TestRegistryAuthFailureOnlyTrustsTheRegistry(t *testing.T) {
	auth := []string{
		`{"errors":[{"code":"UNAUTHORIZED","message":"authentication required"}]}`,
		`Error response from daemon: unauthorized: authentication required`,
		`denied: requested access to the resource is denied`,
		`401 Unauthorized`,
	}
	for _, out := range auth {
		if !RegistryAuthFailure(out) {
			t.Errorf("没认出「要登录」：%q", out)
		}
	}
	plain := []string{"", "命令超时（300s）", "disk quota exceeded", "no space left on device"}
	for _, out := range plain {
		if RegistryAuthFailure(out) {
			t.Errorf("把普通失败当成「要登录」：%q", out)
		}
	}
}

// TestRegistryOfPicksTheHostThatNeedsLogin 只管「该 docker login 到哪儿」。
func TestRegistryOfPicksTheHostThatNeedsLogin(t *testing.T) {
	cases := map[string]string{
		"docker.m.daocloud.io/prom/prometheus:latest": "docker.m.daocloud.io",
		"prom/prometheus:latest":                      "docker.io",
		"localhost:5000/app":                          "localhost:5000",
		"nginx":                                       "docker.io",
		"gcr.io/x/y@sha256:abc":                       "gcr.io",
	}
	for ref, want := range cases {
		if got := RegistryOf(ref); got != want {
			t.Errorf("RegistryOf(%q) = %q（期望 %q）", ref, got, want)
		}
	}
}

// TestAuthHintStaysQuietWithoutEvidence —— 没有证据就不许说成登录问题（否则只是换一种误判）。
func TestAuthHintStaysQuietWithoutEvidence(t *testing.T) {
	failed := [][2]string{{"prom/prometheus", "命令超时（300s）"}}
	if hint := AuthHint(failed); hint != "" {
		t.Errorf("没有 401 证据却回了 %q", hint)
	}
	withAuth := [][2]string{{"docker.m.daocloud.io/x/y", "unauthorized"}}
	if hint := AuthHint(withAuth); hint != "docker.m.daocloud.io" {
		t.Errorf("有证据时该指向那个注册表，回了 %q", hint)
	}
}
