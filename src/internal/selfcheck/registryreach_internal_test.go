package selfcheck

import "testing"

func TestRegistryUnreachableOnlyTrustsTransportEvidence(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   bool
	}{
		{"真机上的加速源超时", unreachableMirror, true},
		{"真机上的 Docker Hub 直连失败", unreachableDirect, true},
		{"证书不对（也算连不上）", "tls: failed to verify certificate: x509: certificate is valid for localhost", true},
		{"域名解析不了", "dial tcp: lookup registry.example.com: no such host", true},
		{"占位串（金标里的样子）", "见上方输出", false},
		{"源是通的但没这个标签", "Error response from daemon: manifest unknown", false},
		{"要登录", "unauthorized: authentication required", false},
		{"磁盘满了", "no space left on device", false},
		{"空", "", false},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := RegistryUnreachable(item.output); got != item.want {
				t.Fatalf("RegistryUnreachable(%q) = %v，期望 %v", item.output, got, item.want)
			}
		})
	}
}
