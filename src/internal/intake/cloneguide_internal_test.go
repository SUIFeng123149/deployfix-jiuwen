package intake

import (
	"os"
	"strings"
	"testing"
)

// TestSystemCloneExplainsPrivateRepos 是**源码守卫**：`ExplainAuthFailures` 只在生产装配里打开。
//
// 为什么必须是守卫而不是普通单测：金标 `netproxy/clone` 域的 `auth_error_no_retry` 用例冻着
// 认证失败时的 `error` 原文 —— 一旦有人在默认值上打开它，那条金标会红，但"红的理由"看起来
// 像金标过期。把接线钉在这里，改的人先看到这句话。
func TestSystemCloneExplainsPrivateRepos(t *testing.T) {
	data, err := os.ReadFile("system.go")
	if err != nil {
		t.Fatalf("读不到 system.go：%v", err)
	}
	source := string(data)
	for _, want := range []string{"ExplainAuthFailures: true", "netproxy.System().Clone("} {
		if !strings.Contains(source, want) {
			t.Fatalf("生产克隆没有接上私有仓库提示（缺 %q）", want)
		}
	}
}

// TestSystemCloneWiresTheCredentialResolver 源码守卫：凭据解析器必须在**生产装配**里接上。
//
// 为什么是守卫：`[git.credentials]` 没配时解析器返回 nil（老行为），所以这条链路在
// 金标和绝大多数单测里都**走不到** —— 没守卫就等于"代码写了、没人走"（同 D87 的道理）。
func TestSystemCloneWiresTheCredentialResolver(t *testing.T) {
	data, err := os.ReadFile("system.go")
	if err != nil {
		t.Fatalf("读不到 system.go：%v", err)
	}
	source := string(data)
	for _, want := range []string{"gitCredentialFrom(cfg, getenv, secrets.SystemKeychain()",
		"Credential: credential"} {
		if !strings.Contains(source, want) {
			t.Fatalf("生产克隆没有接上凭据解析器（缺 %q）", want)
		}
	}
	if strings.Contains(source, "systemClone(gateEnvOf(opts.GateEnv))") {
		t.Fatal("装配点又只传了 getenv —— 配置进不去，凭据永远取不到")
	}
}
