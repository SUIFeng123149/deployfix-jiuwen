package intake

import (
	"os"
	"strings"
	"testing"
)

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
