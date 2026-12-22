package agent

import (
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"deployfix/src/internal/pyjson"
)

// 交付对账（v0.56.76）的判据。
//
// 这一层的口径是**纯字符串/集合事实**：只判"某个探测到的交付单元**有没有进过用户眼前**"，
// **不判"做完没有"**（那需要运行时证据，硬猜会变成假警报）。所以判据也照这个口径写。

func deliveryAgent(siblings ...*pyjson.Object) *Agent {
	items := make([]any, 0, len(siblings))
	for _, item := range siblings {
		items = append(items, item)
	}
	return &Agent{ctx: &Context{SiblingRepos: items}}
}

func siblingItem(label string, source string) *pyjson.Object {
	item := pyjson.NewObjectFrom(pyjson.F("label", label))
	if source != "" {
		item.Set("source", source)
	}
	return item
}

// TestUndeliveredUnitsIsEmptyWithoutSiblings 是**零金标影响**的落点：没有候选 ⇒ 恒返回空。
//
// 所有既有金标用例都不设 `SiblingRepos` ⇒ 预算载荷与终局摘要一个字都不加 ⇒ 逐字节不变。
func TestUndeliveredUnitsIsEmptyWithoutSiblings(t *testing.T) {
	if got := deliveryAgent().undeliveredUnits(); len(got) != 0 {
		t.Errorf("没有候选时必须是空：%#v", got)
	}
	// 空的兄弟清单也要走 `setUndelivered` 那条路，确认它**不写键**。
	object := pyjson.NewObjectFrom(pyjson.F("message", "token 预算已用 60%"))
	deliveryAgent().setUndelivered(object)
	if _, present := object.Get("undelivered"); present {
		t.Error("空清单时 `setUndelivered` 绝不许写这个键（写了就打红 agent 金标的载荷键集合）")
	}
	if got := pyjson.CanonicalString(object); !strings.Contains(got, `"message"`) {
		t.Errorf("对象本体不该被动过：%s", got)
	}
}

// TestUndeliveredUnitsFollowsTheApprovedPlan 复刻真实事故的两种走向：
// 计划里**提过**这个单元（哪怕写的是「⏸ 未纳入」）⇒ 用户看见过 ⇒ 不算未交付；
// 计划里**从没提过** ⇒ 正是事故的形状 ⇒ 必须报出来。
func TestUndeliveredUnitsFollowsTheApprovedPlan(t *testing.T) {
	vue3 := siblingItem("yudao-ui-admin-vue3", "https://gitee.com/yudaocode/yudao-ui-admin-vue3")

	// ① 计划里从没提过它（事故形状：计划只写后端）⇒ 报"未交付"。
	a := deliveryAgent(vue3)
	a.approvedPlan = []string{"阶段1 启动中间件", "阶段2 构建并启动后端"}
	got := a.undeliveredUnits()
	if len(got) != 1 || got[0] != "yudao-ui-admin-vue3" {
		t.Fatalf("计划没提过的单元必须报出来，实际 %#v", got)
	}

	// ② 计划首项写了「⏸ 未纳入（用户未选择）」⇒ 用户看见过并批了 ⇒ **不许**再报（反证）。
	a = deliveryAgent(vue3)
	a.approvedPlan = []string{
		"【本次交付范围】✅ 后端服务；⏸ 未纳入（用户未选择）：yudao-ui-admin-vue3",
	}
	if got := a.undeliveredUnits(); len(got) != 0 {
		t.Errorf("计划里交代过的单元不该再报（会变成对用户的假警报）：%#v", got)
	}

	// ③ 计划里只写了**地址**（没写标签）也要算交代过 —— 按 label/source 任一命中。
	a = deliveryAgent(vue3)
	a.approvedPlan = []string{"【本次交付范围】后端 + https://gitee.com/yudaocode/yudao-ui-admin-vue3"}
	if got := a.undeliveredUnits(); len(got) != 0 {
		t.Errorf("命中 source 也算交代过：%#v", got)
	}

	// ④ 已经**接进来**的组件（`ctx.Components`）同样算交代过。
	a = deliveryAgent(vue3)
	a.ctx.Components = []any{siblingItem("前端管理后台", "https://gitee.com/yudaocode/yudao-ui-admin-vue3")}
	if got := a.undeliveredUnits(); len(got) != 0 {
		t.Errorf("已接入的组件不该再报：%#v", got)
	}
}

// TestGapNoticeNeverPointsAtAPlanThatDoesNotExist 是 v0.56.106 的判据：
// **文案不许断言没发生过的事**。
//
// 真机会话 `s492ac7e53a` 的终局摘要写着「—— 详见计划里的「本次交付范围」」，而那一场
// 会话 49 条事件里**一条 `submit_plan` 都没有** ⇒ 用户点过去什么都没有。同族教训见
// `internal/web/scopewatch.go::scopeUnconfirmedMessage`（不许写「用户未选择」，因为用户
// 压根没被问过）。
func TestGapNoticeNeverPointsAtAPlanThatDoesNotExist(t *testing.T) {
	pending := []string{"yudao-ui-admin-vue3"}
	withPlan := gapNotice(pending, true)
	if !strings.Contains(withPlan, "详见计划里的「本次交付范围」。") {
		t.Errorf("批过计划时就该指过去（那是真存在的东西）：%q", withPlan)
	}
	noPlan := gapNotice(pending, false)
	if strings.Contains(noPlan, "详见计划里") {
		t.Errorf("没批过计划的会话不许说「详见计划里」—— 那是空指向：%q", noPlan)
	}
	for _, want := range []string{"⚠ 未完成", "1 个交付单元", "yudao-ui-admin-vue3", "还没有批准过计划"} {
		if !strings.Contains(noPlan, want) {
			t.Errorf("没批过计划时也必须留下 %q：%q", want, noPlan)
		}
	}
	// 篇幅纪律不变：两种收尾都在预算内（`last_message` 那一刀只有 400 字）。
	if got := utf8.RuneCountInString(noPlan); got > noticeCeiling {
		t.Errorf("没批过计划那一版也不能撑破上限：%d > %d", got, noticeCeiling)
	}
}

// TestGapNoticeLeadsTheSummary 反证"顶格"这一条：缺口提示必须能被 400 字符截断**留下**。
//
// `deployed.json` 的 `last_message` 是 `report.summary[:400]`（参考实现行为，被金标钉着）。
// 真实事故里被截掉的恰好是结论结尾那段"未完成项" ⇒ 唯一的解法是把它放到**开头**。
func TestGapNoticeLeadsTheSummary(t *testing.T) {
	notice := gapNotice([]string{"yudao-ui-admin-vue3", "yudao-ui-mall-uniapp"}, true)
	if !strings.HasPrefix(notice, "⚠ 未完成") {
		t.Errorf("缺口提示必须以警示开头：%q", notice)
	}
	for _, want := range []string{"2 个交付单元", "yudao-ui-admin-vue3", "yudao-ui-mall-uniapp"} {
		if !strings.Contains(notice, want) {
			t.Errorf("缺口提示里缺少 %q：%q", want, notice)
		}
	}
	// 反证：把提示顶在一段很长的摘要前面，前 400 个字符里必须**仍然看得见**它。
	long := notice + strings.Repeat("后端部署细节。", 200)
	head := []rune(long)
	if len(head) > 400 {
		head = head[:400]
	}
	if !strings.Contains(string(head), "yudao-ui-admin-vue3") {
		t.Error("缺口提示落在前 400 字符之外 —— 那就等于又被截掉了")
	}
}

// TestNoteTerminalFeedsBothLandingPoints v0.56.99（P0-②）：顶格提示必须**同时**落在
// 「用户看到的结论」与「会话记录」这两个落点上 —— 历史事故就是只落前者。
//
// 两个落点在代码里是两次 `Set`（`deployed.json` 的 `last_message` 来源是 `report.Summary`，
// `sessions.summary` 是 `Store.SetSummary`），所以判据分两半：这里判**同一个纯函数**产出的
// 文本一致；接线（两处真的都调它）由 `TestActionsWiresNoteTerminalIntoBothStores` 判。
func TestNoteTerminalFeedsBothLandingPoints(t *testing.T) {
	pending := []string{"yudao-ui-admin-vue3"}
	body := "修复完成并验证通过"
	noted := noteTerminal(pending, true, body)
	if !strings.HasPrefix(noted, "⚠ 未完成：") {
		t.Errorf("提示必须顶格：%q", noted)
	}
	if !strings.HasSuffix(noted, body) {
		t.Errorf("原文必须原样留在提示之后（`report.summary[:400]` 那份也要能读出结论）：%q", noted)
	}
	// 同一支函数、同一份入参 ⇒ 两个落点的文本**逐字节相同**。
	if again := noteTerminal(pending, true, body); again != noted {
		t.Errorf("同一入参必须产同一文本（两个落点靠这一条才不打架）：%q / %q", noted, again)
	}
	// 空对账 ⇒ 一个字都不加（既有金标逐字节不变；这一条与 `gapNotice` 的用法一致）。
	if got := noteTerminal(nil, true, body); got != body {
		t.Errorf("空对账不许加任何字：%q", got)
	}
	// 兜底档：agent 在 `mark_done` 缺摘要时写的那句友好文本，也必须被同一支函数贴提示
	// （否则「会话记录」与「我的项目」在"模型没给摘要"时又会分成两句话）。
	if got := noteTerminal(pending, true, "修复完成并验证通过"); !strings.Contains(got, "修复完成并验证通过") {
		t.Errorf("兜底文本也要走同一支：%q", got)
	}
}

// TestActionsWiresNoteTerminalIntoBothStores 是**接线判据**：`onMarkDone` 与 `escalate`
// 两处终局都必须让「会话记录」与「报告」走**同一支** `noteTerminal`。
//
// ⚠ 判据强度上限（如实登记）：字符串判据，拦的是"谁把其中一处改回只贴报告"。
// 本包的金标域只覆盖 emit 载荷与消息序列，`sessions.summary` 不在其中 ⇒ 这一格没有运行时判据。
func TestActionsWiresNoteTerminalIntoBothStores(t *testing.T) {
	source, err := os.ReadFile("actions.go")
	if err != nil {
		t.Fatalf("读 actions.go 失败：%v", err)
	}
	text := string(source)
	wants := []struct {
		literal string
		count   int
		why     string
	}{
		{
			literal: "a.deps.Store.SetSummary(report.SessionID, noteTerminal(pending, a.gotApprovedPlan, done))",
			count:   1,
			why:     "`mark_done` 的会话记录没贴上提示 ⇒ 它仍会与「我的项目」那份矛盾",
		},
		{
			literal: "report.Summary = noteTerminal(pending, a.gotApprovedPlan, report.Summary)",
			count:   1,
			why:     "`mark_done` 的报告没贴上提示 ⇒ 用户看不到缺口",
		},
		{
			literal: "a.deps.Store.SetSummary(report.SessionID, noteTerminal(pending, a.gotApprovedPlan, summary))",
			count:   1,
			why:     "`escalate`（转人工）那一路同样会让两份结论分叉",
		},
		{
			literal: "report.Undelivered = pending",
			count:   2,
			why: "两处终局都要把自己的对账结果交出去 —— `run.go` 的 `terminalIncomplete`" +
				"（P0-③ 的 `last_result`）读的就是它",
		},
	}
	for _, want := range wants {
		if got := strings.Count(text, want.literal); got < want.count {
			t.Errorf("`actions.go` 里 %q 出现 %d 次（至少要 %d 次）—— %s",
				want.literal, got, want.count, want.why)
		}
	}
}

// TestSetUndeliveredWritesOnlyWhenNonEmpty 正面：有缺口时键真的写进去了（含保序）。
func TestSetUndeliveredWritesOnlyWhenNonEmpty(t *testing.T) {
	a := deliveryAgent(siblingItem("yudao-ui-admin-vue3", ""), siblingItem("yudao-ui-mall-uniapp", ""))
	object := pyjson.NewObjectFrom(pyjson.F("message", "token 预算已用 85%"))
	a.setUndelivered(object)
	value, present := object.Get("undelivered")
	if !present {
		t.Fatal("有缺口时 `undelivered` 必须写进去")
	}
	items, ok := value.([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("应当是 2 条保序标签，实际 %#v", value)
	}
	if items[0] != "yudao-ui-admin-vue3" || items[1] != "yudao-ui-mall-uniapp" {
		t.Errorf("顺序必须是候选顺序：%#v", items)
	}
}
