package web

// 会话收尾那两个**新决定**的判据（P0-② / P0-③，v0.56.99）。
//
// 它们判的是同一件事的两面 —— **用户看到的结论到底是哪一份**：
//
//	① `recordTerminalSummary`：`sessions.summary`（「会话记录」）要写成**用户真正看到的那份**
//	   终局摘要，而不是 agent 在 `mark_done` 里写的、**不含观察者那本台账**的那一份；
//	② `terminalIncomplete`：本次交付**算不算完成**（决定 `deployed.json` 的
//	   `last_result` 记 `ok` 还是 `partial`）。
//
// 为什么不能只靠 `scopewatch_internal_test.go`：那一条判的是"顶格提示怎么拼"，
// 它**自己**把提示递给摘要 —— `run.go` 若哪天忘了把这份摘要写回会话记录 / 忘了把它
// 折成 `Incomplete`，那条照样全绿（`go-lessons` 第 218 条：判据在、分支没被走到）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

// TestTerminalIncomplete 真值表：**两本台账任一说"没到齐"就算不完整**，都没说话才算完整。
//
// 两本台账是"有意为之的第二实现"（见 `scopewatch.go` 的 C 段注释）：
//   - 模型那本 = `report.Undelivered`（`agent/delivery.go::undeliveredUnits` 的原始快照）；
//   - 观察者那本 = 终局摘要被改写（`scopeTerminalSummary` 的实测现实对账）。
//
// 少认一本就会漏：只认模型那本 ⇒ 观察者探到源码没到位时结果格谎报 `ok`；
// 只认观察者那本 ⇒ watcher 没装（`DetectFS` 为 nil 的装配）时同样谎报。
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

// TestRecordTerminalSummaryWritesOnlyWhenTheConclusionChanged —— 真库、真 IO。
//
// 两条判据：
//   - **两本台账都没说话** ⇒ 一个字都不动。这一条是"既有路径零行为变化"的地基：
//     `mark_done` 缺摘要时会写友好的兜底（`修复完成并验证通过`），而报告走的是
//     `verify_probe` 的输出 —— 无条件覆盖会把那句兜底冲掉（那是被金标钉着的口径）。
//   - **观察者那本说了话** ⇒ 会话记录必须变成用户看到的那份（改前它永远是 agent 那份）。
func TestRecordTerminalSummaryWritesOnlyWhenTheConclusionChanged(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("开库失败：%v", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Create("sterminal01", "/proj", "local", pyjson.NewObjectFrom()); err != nil {
		t.Fatalf("建会话失败：%v", err)
	}
	// agent 那一份（`mark_done` 的友好兜底）与报告那一份**本来就不同** ——
	// 这正是"不许无条件覆盖"的场景。
	const agentWrote = "修复完成并验证通过"
	const reportSays = "容器全 Up"
	if err := db.SetSummary("sterminal01", agentWrote); err != nil {
		t.Fatalf("写摘要失败：%v", err)
	}

	// ① 两本台账都没说话：`summary` 就是报告那份（`run.go` 里 `summary := report.Summary`）
	//    ⇒ 不许动会话记录。
	recordTerminalSummary(db, "sterminal01", reportSays, &agent.Report{Summary: reportSays})
	if got := storedSummary(t, db, "sterminal01"); got != agentWrote {
		t.Errorf("结论没变时会话记录不许被改写：%q（期望仍是 agent 写的那份 %q）", got, agentWrote)
	}

	// ② 观察者那本说了话（`summary != report.Summary`）⇒ 会话记录必须跟上。
	noticed := "⚠ 未完成：本次探测到 1 个交付单元从未进入部署范围（前端）\n\n" + reportSays
	recordTerminalSummary(db, "sterminal01", noticed, &agent.Report{Summary: reportSays})
	if got := storedSummary(t, db, "sterminal01"); got != noticed {
		t.Errorf("观察者对账说了话，会话记录必须写成用户看到的那份，实际 %q", got)
	}

	// ③ 模型那本说了话（文本相同、但 `Undelivered` 非空）⇒ 同样要写一次。
	//    哨兵值证明"真的写了"，而不是"碰巧本来就是那句"。
	//    （这一支按现在的 agent 侧写法文本已经一致了 —— 留着是为了让
	//    "会话记录 == 用户看到的结论"成为 web 层的**不变式**，不依赖 agent 那一格的写法。）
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

// TestRunSessionWiresTerminalSummaryAndIncomplete 是**接线判据**（`go/parser` 之外的字面量版，
// 与 `backfill_wiring_test.go` 同一套做法）。
//
// ⚠ 判据强度上限（如实登记）：这是字符串判据 —— 把调用包进 `if false {}` 照样绿。
// 它拦的是"谁把这两条接线删了/漏了"：**没有它**，两个函数再正确也只是躺在那里，
// 用户在界面上看到的仍然是两份互相矛盾的结论（`run.go` 跑一次真会话要 LLM 与网络，
// 本机跑不了 ⇒ 这一格没有运行时判据）。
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
