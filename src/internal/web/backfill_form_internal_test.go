package web

import (
	"testing"

	"deployfix/src/internal/deployed"
)

func TestRegisteredFormWritesRealDeployMethod(t *testing.T) {
	cases := []struct {
		deployMethod string
		wantForm     string
		wantFace     string
	}{
		// 容器形态：compose 原样，其余按真实值写（不再折叠成 compose）。
		{"compose", "compose", deployed.FaceContainers},
		{"dockerfile", "dockerfile", deployed.FaceNone},
		{"helm", "helm", deployed.FaceNone},
		{"k8s", "k8s", deployed.FaceNone},
		{"systemd", "systemd", deployed.FaceNone},
		{"local", "local", deployed.FaceLocal},
		{"script", "local", deployed.FaceLocal},
		{"deps", "compose", deployed.FaceContainers},
		{"container", "compose", deployed.FaceContainers},
		{"", "local", deployed.FaceLocal},
		{"unknown", "local", deployed.FaceLocal},
		{"no-such-method", "local", deployed.FaceLocal},
	}
	for _, item := range cases {
		name := item.deployMethod
		if name == "" {
			name = "<empty>"
		}
		t.Run(name, func(t *testing.T) {
			form := registeredForm(item.deployMethod)
			if form != item.wantForm {
				t.Fatalf("registeredForm(%q)=%q（要 %q）", item.deployMethod, form, item.wantForm)
			}
			if face := deployed.ManageFaces(form); face != item.wantFace {
				t.Fatalf("ManageFaces(%q)=%q（要 %q）—— 写入侧与读取侧对不上", form, face, item.wantFace)
			}
		})
	}
}

func TestRegisteredFormKeepsComposeIDempotent(t *testing.T) {
	if got := registeredForm("compose"); got != "compose" {
		t.Fatalf("compose 必须保持 compose（老数据逐字节不变），实际 %q", got)
	}
}
