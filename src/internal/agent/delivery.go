package agent

import (
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/pyjson"
)

// ── 交付对账（v0.56.76）────────────────────────────────────────────────────────
//
// 要解决的问题（用户原话）：「我给 deployfix 一个地址，其中包含前端和后端，但是是分离的仓库，
// 正常来讲应该询问用户需要部署哪些吧，而不是自己闷头干只弄出来一个后端，然后直接把前端丢了」。
//
// # 口径：只判"**有没有进过用户眼前**"，**不判"做完没有"**
//
// 真实事故的形状**不是**"用户选了前端但没做完"，而是 —— **前端从来没进过用户眼前**：
// 计划第 6 步原文「前端管理后台（**按剩余时间决定**）……如构建受阻，先保证后端 API 可用」，
// 用户批的就是这份把范围悬空了的计划，跑到 60% 时前端被静默丢掉。
//
// 所以这一层只做**可复核的字符串/集合运算**：
//
//	应交付 = `ctx.SiblingRepos`（`intake.SiblingRepos` 探到的兄弟仓库候选）
//	已交代 = ① 该单元的 label / source / missing_path 出现在**已获批的计划原文**里
//	          （出现在里面 = 用户看见过并批了，哪怕写的是「⏸ 未纳入」）；
//	          ② 出现在**本会话已接入的组件**里（`ctx.Components`）。
//	未交付 = 应交付 − 已交代
//
// **故意不做**"做完了没有"的判断 —— 那需要运行时证据，本层没有；硬猜就会变成假警报，
// 把用户明确排除掉的单元也报成"未完成"。宁可少报，不可乱报（与 `intake.SiblingRepos`
// 同一条"只认显式证据"的纪律）。
//
// # 零金标影响
//
// `ctx.SiblingRepos` 在**所有**既有金标用例里都是空的（那一格是 v0.56.76 新增、用例不设它）
// ⇒ 本函数恒返回空 ⇒ 调用方（预算事件、终局摘要）一个字都不加 ⇒ 逐字节不变。

// undeliveredUnits 返回"探测到了、但既没进过用户眼前、也没接进来"的交付单元标签（保序去重）。
func (a *Agent) undeliveredUnits() []string {
	if a.ctx == nil || len(a.ctx.SiblingRepos) == 0 {
		return nil
	}
	planText := strings.Join(a.approvedPlan, "\n")
	componentText := objectsTextOf(a.ctx.Components)
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range a.ctx.SiblingRepos {
		item, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		label := pyStr(objectValue(item, "label"))
		source := pyStr(objectValue(item, "source"))
		missing := pyStr(objectValue(item, "missing_path"))
		key := label
		if key == "" {
			key = source
		}
		if key == "" {
			key = missing
		}
		if key == "" || seen[key] {
			continue
		}
		if mentionedIn(planText, label, source, missing) ||
			mentionedIn(componentText, label, source, missing) {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

// gapNotice 拼交付对账的**顶格提示**（放在 `report.Summary` 的**开头**）。
//
// 为什么必须放开头：`deployed.json` 的 `last_message` 是 `report.summary[:400]`（**参考实现的
// 行为**，被 `testdata/golden/backfill` 的 `summary_truncated_to_400_chars` 钉着，`src/**` 按
// D52 不能动）—— 真实事故里被截掉的恰好就是**结论结尾**那段"未完成项"。加在开头是**绕开**
// 截断，而不是去改截断。
//
// v0.56.99（P1-⑥）：**顶格 ≠ 装得下**。点名清单要有篇幅预算 —— 真实事故（会话
// `se10b382021`）里 `node_modules/*/README.md` 被判成交付单元，pending 上百条，清单一口
// 吃光 400 个字，用户看到半个名单 + 半句话（连收尾提示都没了）。装不下就退化成
// 「A、B…等 N 个」：**计数与收尾提示一个字不少，点名有预算**。
//
// ⚠ 与 `internal/web/scopewatch.go` 的 `scopeGapNotice` 必须**逐字同形**（那边是
// **有意为之的第二实现**，见 `scopewatch.go` 的 C 段注释）；预算常量也照抄一份。
//
// v0.56.106：`hasPlan` 决定收尾那句指向哪里 —— 见 `gapNoticeTail`。
func gapNotice(pending []string, hasPlan bool) string {
	return clipNotice("⚠ 未完成：本次探测到 "+itoa(len(pending))+" 个交付单元从未进入部署范围（"+
		enumeratedNames(pending)+"）"+gapNoticeTail(hasPlan)+"\n\n", noticeCeiling)
}

// gapNoticeTail 是缺口提示的收尾指向 —— **文案不许断言没发生过的事**。
//
// 真实事故（会话 `s492ac7e53a`）：用户在终局摘要里读到「—— 详见计划里的「本次交付范围」」，
// 而那一场会话**一条 `submit_plan` 都没有**（transcript 49 条事件里零命中）⇒ 这句指向的是
// 不存在的东西，用户点开计划区什么也没有。同族教训见 `internal/web/scopewatch.go` 的
// `scopeUnconfirmedMessage`（不能写「用户未选择」，因为用户压根没被问过）。
//
// 所以只在**真的批过计划**时才说"详见计划里"；没批过就如实说没批过 —— 顺带解释
// "为什么这些单元全被算成未交付"（没有批准过的计划 = 没有任何单元进过用户确认）。
func gapNoticeTail(hasPlan bool) string {
	if hasPlan {
		return "—— 详见计划里的「本次交付范围」。"
	}
	return "—— 还没有批准过计划，这些交付单元都没进过你的确认。"
}

// clipNotice 是告警篇幅的**硬保证**（与 `internal/web/scopewatch.go` 的 `clipNotice` 同形）：
// 无论清单怎么退化（超长名字、几百条），这一段都不许超过预算 —— 收尾补「…\n\n」，
// 省略号说明"这里少了东西"，空行保持段与段之间的分界（web 侧的段预算按空行切段）。
func clipNotice(notice string, budget int) string {
	runes := []rune(notice)
	if len(runes) <= budget {
		return notice
	}
	const suffix = "…\n\n"
	room := budget - len([]rune(suffix))
	if room < 0 {
		room = 0
	}
	return string(runes[:room]) + suffix
}

// 篇幅预算（与 `internal/web/scopewatch.go` 的同名常量**逐字同形**）。
const (
	noticeListBudget = 60
	noticeNameRunes  = 40
	// noticeCeiling 是本告警**自己**的上限（v0.56.99，P1-⑥）。
	//
	// `last_message` 那一刀只有 400 个字（`internal/web/backfill.go::lastMessageRuneLimit`），
	// 而这 400 个字里同时挤着：web 侧那份**逐字同形**的告警（自己也有上限）与结论正文的开头。
	// 280（web 侧 noticeBudget）+ 120（本值）= 400 ≤ 400 —— 两边合起来正好用满那一刀，
	// 这条算术由 web 侧的 `TestNoticeBudgetLeavesRoomForTheConclusion` 与这边的
	// `TestGapNoticeFitsInTheLastMessageCut` 两头钉住（两份实现各自编译单元，import 不了
	// 对方的常量，所以只能各自钉）。
	noticeCeiling = 120
)

// enumeratedNames 点名列清单（预算内），被省下的折成「…等 N 个」。
func enumeratedNames(names []string) string {
	clipped := make([]string, 0, len(names))
	used := 0
	dropped := 0
	for index, name := range names {
		text := clipRunes(name, noticeNameRunes)
		cost := utf8.RuneCountInString(text)
		if index > 0 {
			cost++
		}
		if used+cost > noticeListBudget && index > 0 {
			dropped = len(names) - index
			break
		}
		used += cost
		clipped = append(clipped, text)
	}
	out := strings.Join(clipped, "、")
	if dropped > 0 {
		out += "…等 " + itoa(dropped) + " 个"
	}
	return out
}

// clipRunes 按 rune 截到 n（带省略号）。
func clipRunes(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n || n <= 0 {
		return text
	}
	if n == 1 {
		return "…"
	}
	return string(runes[:n-1]) + "…"
}

// noteTerminal v0.56.99（P0-②）：把交付对账的顶格提示贴到一段**终局文本**上。
//
// **两个落点共用这一支**：`sessions.summary`（会话记录）与 `report.Summary`（用户看到的
// 结论 + web 回填 `deployed.json` 的 `last_message` 的来源）—— 它们必须是同一句话。
//
// 历史事故正是"提示只贴进了报告、没贴进会话记录"：用户点开「会话记录」看到
// `修复完成并验证通过`，点开「我的项目」同一行看到 `⚠ 未完成：…`，两份互相矛盾的结论。
// 空对账 ⇒ 一个字都不加（既有金标逐字节不变）。
//
// v0.56.106：收尾指向由 `hasPlan` 决定（见 `gapNoticeTail`）—— 调用方把 `a.gotApprovedPlan()`
// 传进来，于是"没交过计划"的会话不再谎称"详见计划里"。
func noteTerminal(pending []string, hasPlan bool, body string) string {
	if len(pending) == 0 {
		return body
	}
	return gapNotice(pending, hasPlan) + body
}

// setUndelivered 往一个**载荷对象**上写 `undelivered` 键 —— **只在非空时写**。
//
// 为什么必须"非空才写"：`agent` 金标域逐字节（`emit` 载荷按**键集合**比对）冻着预算那几个
// 用例，而所有既有用例里 `SiblingRepos` 都是空的 ⇒ 这个键根本不出现 ⇒ 载荷逐字节不变。
// 先例：`web/run.go` 的 `background_pids`（非空才 `Set`）。
func (a *Agent) setUndelivered(object *pyjson.Object) {
	pending := a.undeliveredUnits()
	if len(pending) == 0 {
		return
	}
	items := make([]any, 0, len(pending))
	for _, label := range pending {
		items = append(items, label)
	}
	object.Set("undelivered", items)
}

// mentionedIn 判这几个标识里有没有哪个出现在 haystack（空串不算命中 —— 空标识不是证据）。
func mentionedIn(haystack string, needles ...string) bool {
	if haystack == "" {
		return false
	}
	for _, needle := range needles {
		if needle != "" && strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

// objectsTextOf 把一串保序对象折成可比对的文本（键序稳定 ⇒ 判据可复现）。
func objectsTextOf(items []any) string {
	parts := make([]string, 0, len(items))
	for _, raw := range items {
		if object, ok := raw.(*pyjson.Object); ok {
			parts = append(parts, pyjson.CanonicalString(object))
		}
	}
	return strings.Join(parts, "\n")
}
