package connections_test

import (
	"testing"

	"deployfix/src/internal/pyjson"
)

// compareJSON 用**两侧共用的规范化文本**比对（键序无关、数字保字面量）：
// 与其它契约域的守卫同一口径 —— 不一致时打印第一处差异，别让人手工 diff。
func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText == wantText {
		return
	}
	t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s\n  第一处差异: %s",
		label, wantText, gotText, firstDiff(gotText, wantText))
}

// firstDiff 指出第一个不同的位置（含前后各 40 个字符的上下文）。
func firstDiff(got, want string) string {
	limit := len(got)
	if len(want) < limit {
		limit = len(want)
	}
	index := 0
	for index < limit && got[index] == want[index] {
		index++
	}
	start := index - 40
	if start < 0 {
		start = 0
	}
	clip := func(text string) string {
		if start > len(text) {
			return ""
		}
		end := index + 40
		if end > len(text) {
			end = len(text)
		}
		return text[start:end]
	}
	return "参考「" + clip(want) + "」/ Go「" + clip(got) + "」"
}
