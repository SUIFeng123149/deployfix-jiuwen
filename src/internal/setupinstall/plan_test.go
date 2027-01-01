package setupinstall_test

import (
	"testing"

	"deployfix/src/internal/setupinstall"
)

// planFor 造一份计划：底座那半（`PlanSource`）直接给，不碰任何注入面。
func planFor(kind string, elevated bool) setupinstall.Plan {
	return setupinstall.BuildPlan(setupinstall.PlanSource{
		Docker:   setupinstall.DockerPlan{Kind: kind, Message: "（探针）", NeedAsk: true},
		Payload:  setupinstall.PayloadInfo{Version: "9.9.9"},
		Elevated: elevated,
	}, "windows", func(string) string { return "" },
		func(string) (string, string) { return `D:\DeployFix`, "default" })
}

func TestPlanNeedsAdminOnlyForInstallingDocker(t *testing.T) {
	cases := []struct {
		kind     string
		elevated bool
		want     bool
		why      string
	}{
		{setupinstall.DockerInstall, false, true, "本机没有 Docker ⇒ 装它要提权（没变）"},
		{setupinstall.DockerInstall, true, false, "已经是管理员 ⇒ 不再提示（没变）"},
		{setupinstall.DockerStart, false, false, "**已装未跑 ⇒ 不需要管理员**（v0.56.63 收窄的那一格）"},
		{setupinstall.DockerStart, true, false, "同上"},
		{setupinstall.DockerReady, false, false, "引擎已在跑 ⇒ 直接复用（没变）"},
		{setupinstall.DockerReady, true, false, "同上"},
	}
	for _, item := range cases {
		plan := planFor(item.kind, item.elevated)
		if plan.NeedsAdmin != item.want {
			t.Errorf("kind=%s elevated=%v：顶层 needs_admin=%v，期望 %v（%s）",
				item.kind, item.elevated, plan.NeedsAdmin, item.want, item.why)
		}
		if plan.Docker.NeedsAdmin != item.want {
			t.Errorf("kind=%s elevated=%v：docker.needs_admin=%v，期望 %v（%s）",
				item.kind, item.elevated, plan.Docker.NeedsAdmin, item.want, item.why)
		}
	}
}

func TestPlanStartKeepsTheSameCopy(t *testing.T) {
	plan := planFor(setupinstall.DockerStart, false)
	if plan.Docker.Kind != setupinstall.DockerStart {
		t.Errorf("kind 被改动了：%q", plan.Docker.Kind)
	}
	if plan.Docker.CheckText != "现在启动 Docker 并等它就绪" {
		t.Errorf("复选框文案被改动了：%q", plan.Docker.CheckText)
	}
	if want := "⚠ （探针）"; plan.Docker.StateText != want {
		t.Errorf("状态文案被改动了：%q（期望 %q）", plan.Docker.StateText, want)
	}
	if plan.Docker.StateColor != "#f2b45e" {
		t.Errorf("状态配色被改动了：%q", plan.Docker.StateColor)
	}
	if got := setupinstall.DockerCheckText(setupinstall.DockerPlan{Kind: setupinstall.DockerInstall}); got != "现在安装 Docker Desktop（含后台服务）" {
		t.Errorf("install 档的文案不对：%q", got)
	}
	// 未知档不许塌成"已就绪"（漏一档 = 静默失效，`go-lessons.md` 第 158 条）。
	if text, _ := setupinstall.DockerStateText(setupinstall.DockerPlan{Kind: "别的"}); text != "Docker 状态未知" {
		t.Errorf("未知档没走「状态未知」那一支：%q", text)
	}
}

func TestBuildPlanRootOrder(t *testing.T) {
	installRoot := func(string) (string, string) { return `C:\Users\x\AppData\Local\DeployFix`, "default" }
	caseRoot, caseEnv, caseDefault := "", "", ""
	caseRoot = setupinstall.BuildPlan(setupinstall.PlanSource{Root: `D:\Apps\DeployFix`},
		"windows", func(name string) string {
			if name == "DEPLOYFIX_SETUP_ROOT" {
				return `E:\env-root`
			}
			return ""
		}, installRoot).RootSource
	caseEnv = setupinstall.BuildPlan(setupinstall.PlanSource{},
		"windows", func(name string) string {
			if name == "DEPLOYFIX_SETUP_ROOT" {
				return `E:\env-root`
			}
			return ""
		}, installRoot).RootSource
	caseDefault = setupinstall.BuildPlan(setupinstall.PlanSource{},
		"windows", func(string) string { return "" }, installRoot).Root
	if caseRoot != "request" || caseEnv != "env" ||
		caseDefault != `C:\Users\x\AppData\Local\DeployFix` {
		t.Errorf("取安装位置的次序不对：root=%q env=%q default=%q", caseRoot, caseEnv, caseDefault)
	}
}
