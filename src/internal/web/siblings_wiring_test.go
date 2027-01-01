package web_test

import (
	"os"
	"strings"
	"testing"
)

func TestRunSessionWiresSiblingReposIntoTheAgentContext(t *testing.T) {
	const runSource = "../../internal/web/run.go"

	calls := calledNames(t, runSource)
	if calls["SiblingRepos"] == 0 {
		t.Error("`run.go` 里找不到 `SiblingRepos(` 调用 —— 交付面探测没接上，" +
			"「计划首项列交付范围」那整套就全落空了")
	}

	raw, err := os.ReadFile(runSource)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", runSource, err)
	}
	source := string(raw)
	if !strings.Contains(source, "SiblingRepos:") {
		t.Error("`run.go` 里找不到 `SiblingRepos:` 那一格 —— 探到了却没交给 Agent 上下文")
	}
	if !strings.Contains(source, "opts.Intake.SiblingRepos(profile.Root)") {
		t.Error("交付面必须以 `profile.Root` 为根探测（否则扫的不是这个工程）")
	}
	if !strings.Contains(source, "session.SetScopeProbe(") {
		t.Error("`run.go` 里找不到 `session.SetScopeProbe(` —— 计划审批那一刻没人再探，" +
			"勾选框就永远不会出现")
	}
}

func TestRunSessionWiresRequiredServicesIntoTheAgentContext(t *testing.T) {
	const runSource = "../../internal/web/run.go"

	calls := calledNames(t, runSource)
	if calls["CollectRequiredServices"] == 0 {
		t.Error("`run.go` 里找不到 `CollectRequiredServices(` 调用 —— " +
			"「这个工程还需要哪些外部服务」根本没被算过，中间件就不会进到模型眼前")
	}
	if calls["requiredServicesLanded"] == 0 {
		t.Error("`run.go` 里找不到 `requiredServicesLanded(` —— " +
			"「源码落地才重探」那道便宜闸没接上（每 15 秒 RGlob 一次 Spring 配置是不可接受的）")
	}

	raw, err := os.ReadFile(runSource)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", runSource, err)
	}
	source := string(raw)
	if !strings.Contains(source, "RequiredServices:") {
		t.Error("`run.go` 里找不到 `RequiredServices:` 那一格 —— 算出来了却没交给 Agent 上下文（首条消息那一半）")
	}
	if !strings.Contains(source, "StartScopeWatcher(session, func() []*pyjson.Object {") {
		t.Error("`run.go` 里 `StartScopeWatcher(` 的调用形状变了 —— " +
			"第二条探针（源码落地后重探）必须作为**构造参数**传入")
	}
}
