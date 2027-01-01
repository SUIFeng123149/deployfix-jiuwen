package ui

import (
	"io"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

const DangerConfirmText = "danger"

type SymbolPair struct {
	Symbol   string
	Fallback string
}

var SymbolFallback = []SymbolPair{
	{"✓", "OK"},
	{"✔", "OK"},
	{"✗", "x"},
	{"✘", "x"},
	{"⚠", "!"},
	{"→", "->"},
	{"←", "<-"},
	{"·", "-"},
	{"…", "..."},
	{"—", "-"},
	{"≈", "~"},
	{"≤", "<="},
	{"≥", ">="},
	{"🩺", "[*]"},
	{"📦", "[T]"},
	{"🖧", "[R]"},
	{"✦", "*"},
	{"•", "*"},
}

type VerdictRule struct {
	Tag   string
	Title string
}

var VerdictTitles = []VerdictRule{
	{"健康无异常", "✅ 仓库健康 — 无需修复"},
	{"无法复现", "⚠ 无法复现 — 需要补充环境/信息"},
	{"有故障未修复", "✗ 有故障未修复 — 需人工排查"},
	{"有进展未完成", "⚠ 有进展未完成 — 可 resume 续诊"},
}

var UnreproKeywords = []string{
	"无法复现", "无法部署", "无法验证", "无法创建",
	"无集群", "缺少集群", "缺少 k8s",
}

var TierBadge = []struct {
	Tier  int
	Badge string
}{
	{0, "T0 只读"},
	{1, "T1 项目内"},
	{2, "T2 系统级"},
	{3, "T3 危险"},
}

type Deps struct {
	TargetEncoding func(stream string) string
	CanEncode      func(text string, encoding string) bool
	ReadFile       func(path string) ([]byte, error)
	Sleep          func(seconds float64)
	// Stdout 是进程的标准输出（`safe_print` / `make_console()` 的缺省落点）。
	Stdout func() io.Writer
}

const InjectionPointCount = 5

func (d Deps) Require() {
	missing := make([]string, 0, InjectionPointCount)
	if d.TargetEncoding == nil {
		missing = append(missing, "TargetEncoding")
	}
	if d.CanEncode == nil {
		missing = append(missing, "CanEncode")
	}
	if d.ReadFile == nil {
		missing = append(missing, "ReadFile")
	}
	if d.Sleep == nil {
		missing = append(missing, "Sleep")
	}
	if d.Stdout == nil {
		missing = append(missing, "Stdout")
	}
	if len(missing) > 0 {
		panic("internal/ui：生产装配缺注入点 " + strings.Join(missing, "、") +
			"（缺一项 = 那一步悄悄不做，而调用方以为做了）")
	}
}

type NotNeeded struct {
	Function string
	Why      string
}

func NotNeededSteps() []NotNeeded {
	return []NotNeeded{{
		Function: "ui.console_safe.harden_streams（`win_setup.main` / `release.main` / " +
			"`installer.main` 的第一行）",
		Why: "它把 CPython 文本流的**编码错误策略**设成 `errors=\"replace\"`（不可编码字符降级成 " +
			"`?` 而不抛）。Go 的 `os.Stdout` **直接写字节**，没有\"可重配的错误策略\"这个对象 " +
			"⇒ 造一条等价的空步骤就是\"看起来做过了\"的假账（`internal/install/win/notmigrated.go` " +
			"的 `NotNeededModules` 已按同一条口径登记）。**它的判据一个字没丢**：符号降级那一半" +
			"（不可表示 → 符号表替代 → 逐字符 `?`）就是本包的 `TargetEncoding` / `CanEncode` / " +
			"`SafeText`，三档由金标域 `ui` 的 `console_cases` 与真机验收 `acceptance/54` ③/④ " +
			"逐档喂真值（utf-8 / cp936 / 不存在的编解码器）。",
	}}
}

func NotNeededIsEmpty() bool { return len(NotNeededSteps()) == 0 }

func Constants() *pyjson.Object {
	symbols := make([]any, 0, len(SymbolFallback))
	for _, pair := range SymbolFallback {
		symbols = append(symbols, []any{pair.Symbol, pair.Fallback})
	}
	verdicts := make([]any, 0, len(VerdictTitles))
	for _, item := range VerdictTitles {
		verdicts = append(verdicts, []any{item.Tag, item.Title})
	}
	keywords := make([]any, 0, len(UnreproKeywords))
	for _, word := range UnreproKeywords {
		keywords = append(keywords, word)
	}
	badges := pyjson.NewObject()
	for _, item := range TierBadge {
		badges.Set(strconv.Itoa(item.Tier), item.Badge)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("danger_confirm_text", DangerConfirmText),
		pyjson.F("symbol_fallback", symbols),
		pyjson.F("verdict_titles", verdicts),
		pyjson.F("unrepro_keywords", keywords),
		pyjson.F("tier_badges", badges),
	)
}
