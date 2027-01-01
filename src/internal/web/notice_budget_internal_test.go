package web

import (
	"strings"
	"testing"
	"unicode/utf8"

	"deployfix/src/internal/pyjson"
)

func nodeModulesStylePending(count int, prefix string) []string {
	out := make([]string, 0, count)
	for index := 0; index < count; index++ {
		out = append(out, prefix+"/some-dependency-package-"+itoa(index)+"/README.md")
	}
	return out
}

func TestGapNoticeSurvivesTheLastMessageCut(t *testing.T) {
	// 基线：小清单逐字不变（既有判据 `scopeGapNoticeFor` 吃的就是这一句）。
	small := scopeGapNotice([]string{"yudao-ui-admin-vue3", "yudao-ui-admin-vue2"}, true)
	want := "⚠ 未完成：本次探测到 2 个交付单元从未进入部署范围（" +
		"yudao-ui-admin-vue3、yudao-ui-admin-vue2）—— 详见计划里的「本次交付范围」。\n\n"
	if small != want {
		t.Errorf("小清单的文案不许变（既有判据逐字吃它）：\n得到 %q\n期望 %q", small, want)
	}

	huge := scopeGapNotice(nodeModulesStylePending(500, "node_modules"), true)
	if got := utf8.RuneCountInString(huge); got > noticeBudget {
		t.Errorf("告警自己就 %d 个字（预算 %d）—— 它会被 `summary[:%d]` 切成半句话：\n%s",
			got, noticeBudget, lastMessageRuneLimit, huge)
	}
	for _, wantPart := range []string{"500 个交付单元", "…等 ", "详见计划里的「本次交付范围」。\n\n"} {
		if !strings.Contains(huge, wantPart) {
			t.Errorf("省略名单之后仍然必须留下 %q：\n%s", wantPart, huge)
		}
	}
	// 一条都不许点名是另一种退化（等于没有信息量）。
	if !strings.Contains(huge, "node_modules/some-dependency-package-0") {
		t.Errorf("至少要点名第一条：\n%s", huge)
	}
}

func TestRealityNoticesSurviveTheLastMessageCut(t *testing.T) {
	names := nodeModulesStylePending(400, "node_modules")
	reasons := make([]string, 0, len(names))
	for _, name := range names {
		reasons = append(reasons, name+" —— 只有占位 README / 空目录；没找到构建产物；没有任何在跑的证据")
	}

	for _, item := range []struct {
		what string
		got  string
		tail string
	}{
		{"甲档（实际什么都没做）", scopeNothingNotice(names, reasons, len(names)), "计划里写过它不等于做了它"},
		{"乙档（判不出来）", scopeUndeterminedNotice(names, reasons, len(names)), "缺什么证据"},
	} {
		if got := utf8.RuneCountInString(item.got); got > noticeBudget {
			t.Errorf("%s：告警自己就 %d 个字（预算 %d）—— 它会被 `summary[:%d]` 切掉：\n%s",
				item.what, got, noticeBudget, lastMessageRuneLimit, item.got)
		}
		if !strings.Contains(item.got, item.tail) {
			t.Errorf("%s：收尾那句提示必须留下（那是这条告警的信息量）", item.what)
		}
		if !strings.Contains(item.got, "…") {
			t.Errorf("%s：名单被省下时要显式说出来，不许悄悄少几条", item.what)
		}
	}

	// 小清单仍然逐字列出（不许无端省略）。
	one := scopeNothingNotice([]string{"yudao-ui-admin-vue3"},
		[]string{"yudao-ui-admin-vue3 —— 只有占位 README"}, 1)
	if strings.Contains(one, "…") {
		t.Errorf("只有一条时不该出现省略号：\n%s", one)
	}
	if !strings.Contains(one, "yudao-ui-admin-vue3 —— 只有占位 README") {
		t.Errorf("理由要原样列出：\n%s", one)
	}
}

func TestTerminalNoticeTotalBudgetKeepsWholeSegments(t *testing.T) {
	names := nodeModulesStylePending(300, "node_modules")
	reasons := make([]string, 0, len(names))
	for _, name := range names {
		reasons = append(reasons, name+" —— 只有占位 README / 空目录；没找到构建产物；没有任何在跑的证据")
	}
	full := scopeGapNotice(names, true) +
		scopeNothingNotice(names, reasons, len(names)) +
		scopeUndeterminedNotice(names, reasons, len(names))
	if got := utf8.RuneCountInString(full); got <= noticeBudget {
		t.Fatalf("造件有误：三段合起来才 %d 个字，触发不了总预算", got)
	}

	got := enforceNoticeBudget(full, true)
	if now := utf8.RuneCountInString(got); now > noticeBudget {
		t.Errorf("总预算没兜住：%d 个字（预算 %d）\n%s", now, noticeBudget, got)
	}
	if !strings.HasPrefix(got, "⚠ 未完成：本次探测到 300 个交付单元从未进入部署范围（") {
		t.Errorf("第一段必须整段留着（它优先级最高）：\n%s", got)
	}
	if !strings.Contains(got, "详见计划里的「本次交付范围」。\n\n") {
		t.Error("第一段的收尾提示不许被切")
	}
	if !strings.Contains(got, "段告警因篇幅从略") {
		t.Errorf("丢掉的那几段要显式说出来（不许悄悄吞掉）：\n%s", got)
	}

	short := scopeGapNotice([]string{"yudao-ui-admin-vue3"}, true)
	if got := enforceNoticeBudget(short, true); got != short {
		t.Errorf("装得下就不许动它：\n得到 %q\n期望 %q", got, short)
	}
}

func TestClipNoticeIsAHardCeiling(t *testing.T) {
	long := strings.Repeat("甲", noticeBudget+50)
	got := clipNotice(long, noticeBudget)
	if now := utf8.RuneCountInString(got); now != noticeBudget {
		t.Errorf("硬保证应当正好收到预算：得到 %d 个字（预算 %d）", now, noticeBudget)
	}
	if !strings.HasSuffix(got, "…\n\n") {
		t.Error("被硬收的地方要显式说出省略（省略号），并且保住段边界（空行）")
	}
	if clipNotice(long, noticeBudget+50) != long {
		t.Error("装得下就不许动它")
	}

	// 退化的名字（一条 500 字的"名字"）：三档告警都不许撑破预算，也不许丢掉告警的身份。
	huge := strings.Repeat("超长单元名", 100)
	for _, item := range []struct{ what, got string }{
		{"①", scopeGapNotice([]string{huge}, true)},
		{"甲", scopeNothingNotice([]string{huge}, []string{huge}, 1)},
		{"乙", scopeUndeterminedNotice([]string{huge}, []string{huge}, 1)},
	} {
		if now := utf8.RuneCountInString(item.got); now > noticeBudget {
			t.Errorf("%s 段 %d 个字，超了预算 %d —— 它会被 `summary[:%d]` 切成半句话",
				item.what, now, noticeBudget, lastMessageRuneLimit)
		}
		if !strings.HasPrefix(item.got, "⚠ ") {
			t.Errorf("%s 段必须仍以告警起手：\n%s", item.what, item.got)
		}
	}
}

func TestNoticeBudgetLeavesRoomForTheConclusion(t *testing.T) {
	if noticeBudget >= lastMessageRuneLimit {
		t.Fatalf("预算 %d 不许顶满 %d：那样结论一个字都看不见", noticeBudget, lastMessageRuneLimit)
	}
	if noticeBudget+noticeAgentCeiling > lastMessageRuneLimit {
		t.Errorf("两段告警（web %d + agent %d）合起来超过了 %d",
			noticeBudget, noticeAgentCeiling, lastMessageRuneLimit)
	}
}

func TestTerminalSummaryComposesTheBudgetIntoTheReport(t *testing.T) {
	root := "/proj/yudao"
	names := nodeModulesStylePending(200, "node_modules")
	units := make([]*pyjson.Object, 0, len(names))
	for _, name := range names {
		units = append(units, realityUnit(name, "https://gitee.com/o/"+name, "", ""))
	}
	// 现场齐了（`realityExtra`）：本用例不碰端口采集器，只量篇幅。
	watcher := realitySeededWatcher(root, nil, nil, nil, units)

	reportSummary := "已成功部署并运行。"
	got := scopeTerminalSummary(watcher.session, watcher, reportSummary)
	if !strings.HasSuffix(got, reportSummary) {
		t.Errorf("结论必须**原样**留在最后（一个字都不许改）：\n%s", got)
	}
	notice := strings.TrimSuffix(got, reportSummary)
	if now := utf8.RuneCountInString(notice); now > noticeBudget {
		t.Errorf("组装点的告警段 %d 个字（预算 %d）—— 它会被 `summary[:%d]` 切掉",
			now, noticeBudget, lastMessageRuneLimit)
	}
	if !strings.Contains(notice, "200 个交付单元") {
		t.Errorf("计数不许丢：\n%s", notice)
	}
	// 模拟那一刀：告警 + 结论一起走 `last_message` 的 400 个字。
	head := []rune(got)
	if len(head) > lastMessageRuneLimit {
		head = head[:lastMessageRuneLimit]
	}
	if !strings.Contains(string(head), "node_modules/some-dependency-package-") {
		t.Error("点名必须落在那一刀之内（否则等于没点名）")
	}
}
