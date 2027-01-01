package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

func TestTerminalIncomplete(t *testing.T) {
	cases := []struct {
		why      string
		report   *agent.Report
		summary  string
		expected bool
	}{
		{
			why:      "模型那本报了没交付",
			report:   &agent.Report{Summary: "后端已就绪", Undelivered: []string{"前端"}},
			summary:  "后端已就绪",
			expected: true,
		},
		{
			why:      "观察者那本改写了摘要",
			report:   &agent.Report{Summary: "后端已就绪"},
			summary:  "⚠ 未完成：本次探测到 1 个交付单元从未进入部署范围（前端）\n\n后端已就绪",
			expected: true,
		},
		{
			why:      "两本台账都没说话",
			report:   &agent.Report{Summary: "后端已就绪"},
			summary:  "后端已就绪",
			expected: false,
		},
		{
			why:      "没有报告（防御档）",
			report:   nil,
			summary:  "后端已就绪",
			expected: false,
		},
	}
	for _, item := range cases {
		if got := terminalIncomplete(item.report, item.summary); got != item.expected {
			t.Errorf("%s：terminalIncomplete = %v，期望 %v", item.why, got, item.expected)
		}
	}
}

func TestRecordTerminalSummaryWritesOnlyWhenTheConclusionChanged(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("开库失败：%v", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Create("sterminal01", "/proj", "local", pyjson.NewObjectFrom()); err != nil {
		t.Fatalf("建会话失败：%v", err)
	}
	const agentWrote = "修复完成并验证通过"
	const reportSays = "容器全 Up"
	if err := db.SetSummary("sterminal01", agentWrote); err != nil {
		t.Fatalf("写摘要失败：%v", err)
	}

	recordTerminalSummary(db, "sterminal01", reportSays, &agent.Report{Summary: reportSays})
	if got := storedSummary(t, db, "sterminal01"); got != agentWrote {
		t.Errorf("结论没变时会话记录不许被改写：%q（期望仍是 agent 写的那份 %q）", got, agentWrote)
	}

	noticed := "⚠ 未完成：本次探测到 1 个交付单元从未进入部署范围（前端）\n\n" + reportSays
	recordTerminalSummary(db, "sterminal01", noticed, &agent.Report{Summary: reportSays})
	if got := storedSummary(t, db, "sterminal01"); got != noticed {
		t.Errorf("观察者对账说了话，会话记录必须写成用户看到的那份，实际 %q", got)
	}

	if err := db.SetSummary("sterminal01", "上一轮的旧结论"); err != nil {
		t.Fatalf("写摘要失败：%v", err)
	}
	recordTerminalSummary(db, "sterminal01", agentWrote,
		&agent.Report{Summary: agentWrote, Undelivered: []string{"前端"}})
	if got := storedSummary(t, db, "sterminal01"); got != agentWrote {
		t.Errorf("模型那本说了话 ⇒ 会话记录要写成用户看到的那份，实际 %q", got)
	}
}

// storedSummary 读回 `sessions.summary`（用产品自己的 `Store.Get`，不另造一份 SQL）。
func storedSummary(t *testing.T, db *store.Store, sessionID string) string {
	t.Helper()
	record, err := db.Get(sessionID)
	if err != nil {
		t.Fatalf("读会话失败：%v", err)
	}
	if record == nil {
		t.Fatalf("会话 %s 不存在", sessionID)
	}
	value, _ := record.Get("summary")
	return pyTextValue(value)
}

func TestRunSessionWiresTerminalSummaryAndIncomplete(t *testing.T) {
	source, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	text := string(source)
	wants := []struct {
		literal string
		why     string
	}{
		{
			literal: "recordTerminalSummary(db, session.ID, summary, &report)",
			why: "会话记录没写成用户看到的结论 ⇒ 「会话记录」说成功、「我的项目」说" +
				"「⚠ 未完成」，同一次会话两份互相矛盾的结论（P0-② 又回来了）",
		},
		{
			literal: "incomplete := terminalIncomplete(&report, summary)",
			why: "交付对账的结论没算 ⇒ `last_result` 永远只看终态，HARVEST 一律报 `ok`，" +
				"哪怕同一行的 `last_message` 明写「⚠ 未完成」（P0-③ 又回来了）",
		},
		{
			literal: "Incomplete: incomplete",
			why:     "算出来了却没递给回填 ⇒ 结果格照旧谎报 `ok`（判据在、分支没被走到）",
		},
	}
	for _, want := range wants {
		if !strings.Contains(text, want.literal) {
			t.Errorf("`run.go` 里找不到 %q —— %s", want.literal, want.why)
		}
	}
}
