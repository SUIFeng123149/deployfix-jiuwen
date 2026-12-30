package panel_test

import (
	"slices"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/panel"
)

// 判据 N6-a：给定固定脚本，事件序列必须**逐条一致**（可回放、可比对）。
func TestReplayIsDeterministic(t *testing.T) {
	script := []panel.Event{
		{Seq: 1, Agent: "IntakeScout", Action: "侦察", HandoffTo: "DependencyPlanner", Reason: "形态识别完成"},
		{Seq: 2, Agent: "DependencyPlanner", Action: "编排", HandoffTo: "Diagnoser", Reason: "启动失败，交给诊断"},
		{Seq: 3, Agent: "Diagnoser", Action: "定位根因", HandoffTo: "Verifier", Reason: "已给修复动作"},
		{Seq: 4, Agent: "Verifier", Action: "判定", HandoffTo: "", Reason: "探针通过"},
	}
	first := panel.Replay(script)
	second := panel.Replay(script)
	if !slices.Equal(first, second) {
		t.Fatalf("同样输入两次回放不一致:\n%v\n%v", first, second)
	}
	agents := panel.AgentSequence(first)
	want := []string{"IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier"}
	if !slices.Equal(agents, want) {
		t.Fatalf("agent 序列 = %v, want %v", agents, want)
	}
}

// 每次交棒都必须给理由 —— 没有理由的交接在评审面前等于「甩锅」。
func TestEveryHandoffCarriesReason(t *testing.T) {
	script := []panel.Event{
		{Seq: 1, Agent: "A", Action: "do", HandoffTo: "B", Reason: "有证据"},
	}
	lines := panel.Replay(script)
	if len(lines) != 1 {
		t.Fatalf("lines = %d", len(lines))
	}
	if !panel.HasReason(lines[0]) {
		t.Fatalf("交棒行必须带理由: %q", lines[0])
	}
}

// 空理由必须被**标记**出来，而不是被静默接受。
func TestEmptyReasonIsFlagged(t *testing.T) {
	script := []panel.Event{{Seq: 1, Agent: "A", Action: "do", HandoffTo: "B", Reason: ""}}
	lines := panel.Replay(script)
	if panel.HasReason(lines[0]) {
		t.Fatal("空理由不该被当成有理由")
	}
}
