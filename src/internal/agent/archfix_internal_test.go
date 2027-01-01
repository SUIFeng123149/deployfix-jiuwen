package agent

import (
	"strings"
	"testing"

	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

func TestEscalateReportsTurnCountNotMessageCount(t *testing.T) {
	a, _, _ := gapAgent(nil, true, "ok")
	// 三条 assistant 消息只为证明"不再按条数算"。
	msgs := []any{
		msg("user", "开始"),
		msg("assistant", "第一条"),
		msg("assistant", "第二条"),
		msg("assistant", "第三条"),
	}
	a.iterationNow = 7 // 主循环走到第 7 个工具调用轮次
	final := a.escalate(&Report{SessionID: "s-test"}, &msgs, "转人工理由", true)
	if final.Iterations != 7 {
		t.Fatalf("转人工路径的 Iterations 必须是轮次计数 7（不是 assistant 消息条数 3），实得 %d",
			final.Iterations)
	}
}

func TestIterationNowStartsAtZero(t *testing.T) {
	a, _, _ := gapAgent(nil, true, "ok")
	msgs := []any{msg("assistant", "我还没动手就被叫停了")}
	final := a.escalate(&Report{SessionID: "s-test"}, &msgs, "会话已被用户取消", true)
	if final.Iterations != 0 {
		t.Fatalf("零轮次会话必须报 0，实得 %d", final.Iterations)
	}
}

// TestClampGuardsTightensWarnThresholds 钉住 warn ≤ stop。
// DeployFix 自设的轮次预算已移除，不再拿轮数去缩小护栏。
func TestClampGuardsTightensWarnThresholds(t *testing.T) {
	cases := []struct {
		name     string
		in       Agent
		wantStl  int
		wantStw  int
		wantExpS int
		wantExpW int
		wantWr   int
	}{
		{
			name: "默认配置一格都不动",
			in: Agent{
				stallWarn: 3, stallStop: 6,
				exploreWarn: 6, exploreStop: 10, writeWarn: 6,
			},
			wantStl: 6, wantStw: 3, wantExpS: 10, wantExpW: 6, wantWr: 6,
		},
		{
			name: "warn 大于 stop：warn 跟到 stop（writeWarn 不动）",
			in: Agent{
				stallWarn: 8, stallStop: 6,
				exploreWarn: 12, exploreStop: 10, writeWarn: 6,
			},
			wantStl: 6, wantStw: 6, wantExpS: 10, wantExpW: 10, wantWr: 6,
		},
		{
			name: "用户显式配了更小的 warn：不许抬回去",
			in: Agent{
				stallWarn: 1, stallStop: 6,
				exploreWarn: 2, exploreStop: 10, writeWarn: 2,
			},
			wantStl: 6, wantStw: 1, wantExpS: 10, wantExpW: 2, wantWr: 2,
		},
	}
	for _, item := range cases {
		agent := item.in
		agent.clampGuards()
		if agent.stallStop != item.wantStl || agent.stallWarn != item.wantStw ||
			agent.exploreStop != item.wantExpS || agent.exploreWarn != item.wantExpW ||
			agent.writeWarn != item.wantWr {
			t.Errorf("%s：钳制结果不对\n  stall   stop/warn = %d/%d（期望 %d/%d）\n"+
				"  explore stop/warn = %d/%d（期望 %d/%d）\n  write warn = %d（期望 %d）",
				item.name, agent.stallStop, agent.stallWarn, item.wantStl, item.wantStw,
				agent.exploreStop, agent.exploreWarn, item.wantExpS, item.wantExpW,
				agent.writeWarn, item.wantWr)
		}
	}
}

func TestClosureThresholdHonoursReserve(t *testing.T) {
	cases := []struct {
		name    string
		reserve float64
		ask     float64
		want    float64
	}{
		{"默认（预留 20 / 询问 85）：按预留的 80 收口", 20, 85, 80},
		{"询问比预留更早：按询问的 70 收口", 20, 70, 70},
		{"预留 0：按询问的 85 收口", 0, 85, 85},
		{"询问 0 = 永不询问，不许变成「立刻收口」", 20, 0, 80},
		{"预留 40：40% 就收口", 40, 85, 60},
	}
	for _, item := range cases {
		a := &Agent{closureReserve: item.reserve, budgetAsk: item.ask}
		if got := a.closureThreshold(); got != item.want {
			t.Errorf("%s：closureThreshold()=%v，期望 %v", item.name, got, item.want)
		}
	}
}

func TestOnMarkDonePassesVerifyTargets(t *testing.T) {
	a, _, _ := gapAgent(nil, true, "ok")
	var captured []*pyjson.Object
	a.deps.Registry = gapRegistry{
		probe:     tools.ToolResult{OK: true, Output: "验证通过"},
		probeArgs: &captured,
	}
	call := llm.ToolCall{
		ID:   "call-1",
		Name: "mark_done",
		ParsedArguments: pyjson.NewObjectFrom(
			pyjson.F("summary", "后端已在 8085 起来"),
			pyjson.F("port", 8085),
			pyjson.F("url", "http://127.0.0.1:8085/health"),
			pyjson.F("path", "/health"),
			pyjson.F("service", "web"),
		),
	}
	msgs := []any{}
	final := a.onMarkDone(call, &msgs, 3, &Report{SessionID: "s-test"})
	if final == nil {
		t.Fatal("没有交付面缺口时必须正常收工，却回了 nil")
	}
	if len(captured) != 1 {
		t.Fatalf("内部那次 verify_probe 必须被调用一次，实际 %d 次", len(captured))
	}
	got := pyjson.CanonicalString(captured[0])
	want := `{"path":"/health","port":8085,"service":"web","url":"http://127.0.0.1:8085/health"}`
	if got != want {
		t.Fatalf("透给 verify_probe 的参数不对\n  实际: %s\n  期望: %s", got, want)
	}
	if strings.Contains(got, "summary") {
		t.Errorf("`summary` 是给用户看的，不该递进 verify_probe：%s", got)
	}
}

func TestOnMarkDoneWithoutTargetsKeepsOldShape(t *testing.T) {
	a, _, _ := gapAgent(nil, true, "ok")
	var captured []*pyjson.Object
	a.deps.Registry = gapRegistry{
		probe:     tools.ToolResult{OK: true, Output: "验证通过"},
		probeArgs: &captured,
	}
	msgs := []any{}
	final := a.onMarkDone(gapToolCall("只有 summary"), &msgs, 3, &Report{SessionID: "s-test"})
	if final == nil {
		t.Fatal("应当正常收工")
	}
	if len(captured) != 1 {
		t.Fatalf("内部那次 verify_probe 必须被调用一次，实际 %d 次", len(captured))
	}
	if got := pyjson.CanonicalString(captured[0]); got != "{}" {
		t.Fatalf("没写验证目标时必须传空对象（老形状），实际 %s", got)
	}
}

func TestContextObjectHasNoDeadEvidenceCell(t *testing.T) {
	a := &Agent{
		deps: Deps{ComposeHint: func() string { return "" }},
		ctx: &Context{
			Project:         models.ProjectProfile{Root: "/proj"},
			ToolOutputChars: 4000,
		},
	}
	object := a.contextObject()
	if value, present := object.Get("evidence"); present {
		t.Fatalf("contextObject 里不该再有恒空的 `evidence` 格（实际 %s）——"+
			"要加回来必须先有生产者", pyjson.CanonicalString(value))
	}
}
