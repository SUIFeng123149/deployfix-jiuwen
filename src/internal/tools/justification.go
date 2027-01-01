package tools

import (
	"strings"
)

var placeholderJustifications = map[string]bool{
	"":            true,
	"无":           true,
	"没有":          true,
	"略":           true,
	"不需要":         true,
	"不适用":         true,
	"占位":          true,
	"占位的":         true,
	"随便":          true,
	"随便写":         true,
	"-":           true,
	"--":          true,
	"—":           true,
	"－":           true,
	"n/a":         true,
	"na":          true,
	"none":        true,
	"null":        true,
	"nil":         true,
	"todo":        true,
	"tbd":         true,
	"placeholder": true,
}

var placeholderMarkers = []string{
	"占位",
	"不适用",
	"测试用",
	"仅为测试",
	"placeholder",
}

func normalizeJustification(text string) string {
	shaped := strings.ReplaceAll(text, "\u3000", " ")
	shaped = strings.TrimSpace(shaped)
	shaped = strings.TrimRight(shaped, "。．.，,、；;！!？?…·—-－")
	shaped = strings.TrimSpace(shaped)
	return strings.ToLower(shaped)
}

// placeholderJustification 判断这句话是不是占位符，命中时回命中的那个词（给测试/日志用）。
func placeholderJustification(text string) (string, bool) {
	normalized := normalizeJustification(text)
	if placeholderJustifications[normalized] {
		if normalized == "" {
			return "（空）", true
		}
		return normalized, true
	}
	for _, marker := range placeholderMarkers {
		if strings.Contains(normalized, marker) {
			return marker, true
		}
	}
	return "", false
}

func justificationExcerpt(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "（空）"
	}
	runes := []rune(trimmed)
	if len(runes) <= 40 {
		return trimmed
	}
	return string(runes[:40]) + "…"
}

func justificationRefusal(raw string, display string) string {
	return "justification 写成了占位符（" + justificationExcerpt(raw) + "），等于没写 —— 这条命令**没有执行**：" + display + "\n" +
		"请用一句话说清「这条命令要达成什么 / 看到什么才算成功」，例如「看 8080 有没有人监听，判断服务起没起来」，然后重发同一条命令。\n" +
		"schema 把它标成必填，就是因为审批要拿它判断该不该放行；写「不适用」等于让人闭着眼睛点同意。"
}
