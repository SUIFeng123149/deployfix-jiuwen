package agent

import (
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/pyjson"
)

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

func gapNotice(pending []string, hasPlan bool) string {
	return clipNotice("⚠ 未完成：本次探测到 "+itoa(len(pending))+" 个交付单元从未进入部署范围（"+
		enumeratedNames(pending)+"）"+gapNoticeTail(hasPlan)+"\n\n", noticeCeiling)
}

func gapNoticeTail(hasPlan bool) string {
	if hasPlan {
		return "—— 详见计划里的「本次交付范围」。"
	}
	return "—— 还没有批准过计划，这些交付单元都没进过你的确认。"
}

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

const (
	noticeListBudget = 60
	noticeNameRunes  = 40
	noticeCeiling    = 120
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

func noteTerminal(pending []string, hasPlan bool, body string) string {
	if len(pending) == 0 {
		return body
	}
	return gapNotice(pending, hasPlan) + body
}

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

func objectsTextOf(items []any) string {
	parts := make([]string, 0, len(items))
	for _, raw := range items {
		if object, ok := raw.(*pyjson.Object); ok {
			parts = append(parts, pyjson.CanonicalString(object))
		}
	}
	return strings.Join(parts, "\n")
}
