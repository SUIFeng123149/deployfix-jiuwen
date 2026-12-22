package agent

import (
	"strings"
	"testing"

	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// v0.56.110（架构审查剩下的 P0/P1 小账）的 agent 侧判据。
//
// 这一组钉的是"**判据本身**"，不重复金标：金标冻的是"给定输入产生什么形状"，
// 而这里四条各自回答一个"改前是假的/是死的"的问题 ——
//   - `report.Iterations` 到底用的是哪个单位（P0-④）；
//   - warn 阈值在**小预算**下还发不发得出来（P0-④ 的另一半）；
//   - `closure_reserve_pct` 写的 20% 是否真的生效（P1-⑦）；
//   - `mark_done` 写的验证目标能不能走到 `verify_probe`（P0-②）；
//   - `contextObject` 里那格恒空的 `evidence` 是不是还在（P1-⑤）。

// ── P0-④ 之一：`Iterations` 只有一个单位 = 工具调用轮次 ──────────────────────

// TestEscalateReportsTurnCountNotMessageCount 是 P0-④ 的**行为判据**：
// 转人工路径的 `Iterations` 必须来自主循环的轮次计数器（`iterationNow`），
// 而不是"消息数组里有几条 assistant"。
//
// 改前这里数 assistant 消息：同一个字段在成功路径是"工具调用数"、在转人工路径是
// "模型说了几句话"，下游三处（界面 / eval 聚合 / 验收）当同一个数用，两个数字不可比。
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

// TestIterationNowStartsAtZero 是**取消发生在第一轮之前**那条路的判据：
// 一个工具都没调过时，报 0 才是如实的（改前会报 1 = "有一条 assistant 消息"）。
func TestIterationNowStartsAtZero(t *testing.T) {
	a, _, _ := gapAgent(nil, true, "ok")
	msgs := []any{msg("assistant", "我还没动手就被叫停了")}
	final := a.escalate(&Report{SessionID: "s-test"}, &msgs, "会话已被用户取消", true)
	if final.Iterations != 0 {
		t.Fatalf("零轮次会话必须报 0，实得 %d", final.Iterations)
	}
}

// ── P0-④ 之二：warn 阈值必须参与钳制 ─────────────────────────────────────────

// TestClampGuardsTightensWarnThresholds 是 P0-④ 的另一半。
//
// 病灶：只钳 stop 不钳 warn ⇒ 配 `max_iterations=5` 时 `explore_stop` 被钳到 5、
// `explore_warn` 仍 6 ⇒ 告警永远发不出来就被终止。判据：钳完之后
// **必须 warn ≤ 对应的 stop ≤ max_iterations**（否则"提醒模型收敛"是死代码）。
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
			name: "默认配置（30 轮）一格都不动",
			in: Agent{
				maxIterations: 30, stallWarn: 3, stallStop: 6,
				exploreWarn: 6, exploreStop: 10, writeWarn: 6,
			},
			wantStl: 6, wantStw: 3, wantExpS: 10, wantExpW: 6, wantWr: 6,
		},
		{
			name: "小预算 5 轮：stop 与 warn 一起被钳（writeWarn 不动）",
			in: Agent{
				maxIterations: 5, stallWarn: 3, stallStop: 6,
				exploreWarn: 6, exploreStop: 10, writeWarn: 6,
			},
			wantStl: 5, wantStw: 3, wantExpS: 5, wantExpW: 5, wantWr: 6,
		},
		{
			name: "预算比 warn 还小：warn 跟着降到 stop",
			in: Agent{
				maxIterations: 2, stallWarn: 3, stallStop: 6,
				exploreWarn: 6, exploreStop: 10, writeWarn: 6,
			},
			wantStl: 2, wantStw: 2, wantExpS: 2, wantExpW: 2, wantWr: 6,
		},
		{
			name: "用户显式配了更小的 warn：不许抬回去",
			in: Agent{
				maxIterations: 30, stallWarn: 1, stallStop: 6,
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

// ── P1-⑦：`closure_reserve_pct` 必须真的生效 ────────────────────────────────

// TestClosureThresholdHonoursReserve 钉住"预留是硬约束"的口径。
//
// 改前是 `max(100-reserve, ask)`：reserve=20 + ask=85 ⇒ 收口点被抬到 85%，
// 实际预留只剩 15%，而告警文案还写着"预留收口 20%"（一个不存在的数字）。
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

// ── P0-②：`mark_done` 的验证目标必须走到 `verify_probe` ─────────────────────

// TestOnMarkDonePassesVerifyTargets 是 P0-② 的**行为判据**（不是源码字符串守卫）。
//
// 改前 `onMarkDone` 里那次内部验证是 `executeTool("verify_probe", pyjson.NewObjectFrom(), true)`
// —— 参数恒为空对象，模型在 `mark_done` 里写 `port: 8085` 与引擎实际探什么之间没有通路。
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

// TestOnMarkDoneWithoutTargetsKeepsOldShape 是**反证**：模型没写验证目标时，
// 内部那次 `verify_probe` 收到的必须还是**空对象**（既有金标逐字节不变的前提）。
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

// ── P1-⑤：恒空的 `evidence` 格已经删掉 ──────────────────────────────────────

// TestContextObjectHasNoDeadEvidenceCell 是 P1-⑤ 的守卫。
//
// 那格 `evidence` 永远是空数组（`contextObject` 只在 `Run` 进门时被调一次，那时还没有
// 任何"观察到的错误"），而它对应的提示词整段因此是死代码。删掉之后**不许**有人
// 不接生产者又把它加回来 —— 加回来必须同时给出"数据从哪来"。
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
