package web

// M0 · P3（登记形态）写入侧的判据：backfill 按 deploy_method 写**真实** form 值。
//
// 变更前（参考实现与本仓库 v0.56.185 之前）：六种容器形态统统写 "compose" ⇒ 读取侧
// 对 k8s / helm / dockerfile 工程去跑 `docker compose ps`，必然失败。
// 变更后：compose / dockerfile / helm / k8s / systemd / local 各写各的；认不出的 ⇒ local
// （与今天那条兜底逐字节相同）。
//
// 反证：把 registeredForm 挖空成恒返回 "compose"（旧行为），本文件第一条用例整片红。
//
// 与 deployed 侧的分工：这里只钉**写入值**；「写下去之后界面怎么处理」由
// deployed.ManageFaces 的用例（manage_internal_test.go）钉住。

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
		// 本地面：script 这个历史取值落到 local（今天就是按本地面管的）。
		{"local", "local", deployed.FaceLocal},
		{"script", "local", deployed.FaceLocal},
		// 容器形态的两个历史别名：没有对应的界面面，仍写 compose（与今天逐字节相同）。
		{"deps", "compose", deployed.FaceContainers},
		{"container", "compose", deployed.FaceContainers},
		// 认不出的 / 空值 ⇒ local（与今天那条 `form := "local"` 的兜底一致）。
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
			// 写下去的 form 必须是 22 格那张表认得的**取值**（扩取值，不扩字段）。
			if face := deployed.ManageFaces(form); face != item.wantFace {
				t.Fatalf("ManageFaces(%q)=%q（要 %q）—— 写入侧与读取侧对不上", form, face, item.wantFace)
			}
		})
	}
}

// TestRegisteredFormKeepsComposeIDempotent 钉住「老数据不会突然变红」：
// 已经写着 compose 的登记，重放一次同一个 deploy_method=compose 仍写 compose。
func TestRegisteredFormKeepsComposeIDempotent(t *testing.T) {
	if got := registeredForm("compose"); got != "compose" {
		t.Fatalf("compose 必须保持 compose（老数据逐字节不变），实际 %q", got)
	}
}
