package errs

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Python 语义的 `\b`：RE2 没有 lookaround，所以带词边界的占位替换走"手工边界判定"。
//
// 为什么要这么较真：Python 的 `\w`（含 `\b` 的判定）是 **Unicode 语义** —— 中文字符也算"词字符"，
// 所以 `错误abc12345678` 里的 `abc12345678` **不**是词边界，不该被 HEX 吃掉（金标里有这条用例）。
// Go 的 `\b` 只认 ASCII 词字符，直接用会把中文旁边的 token 误吃掉 —— 于是哈希与 Python 不同，
// 而 `sig_hash` 是 KB 表的主键。
var boundaryCache = map[string]*regexp.Regexp{}

func compile(pattern string) *regexp.Regexp {
	if re, ok := boundaryCache[pattern]; ok {
		return re
	}
	re := regexp.MustCompile(pattern)
	boundaryCache[pattern] = re
	return re
}

// replaceWordBoundary 按 Python 的 `\b` 语义替换：pattern **不含** `\b`，
// 由 wantStart/wantEnd 决定两端是否要求词边界。
func replaceWordBoundary(text, pattern, label string, wantStart, wantEnd bool) string {
	re := compile(pattern)
	matches := re.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	last := 0
	replaced := false
	for _, span := range matches {
		start, end := span[0], span[1]
		if wantStart && !isPythonBoundary(text, start) {
			continue
		}
		if wantEnd && !isPythonBoundary(text, end) {
			continue
		}
		b.WriteString(text[last:start])
		b.WriteString(label)
		last = end
		replaced = true
	}
	if !replaced {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// isPythonBoundary 判断 text 在字节偏移 pos 处是不是 Python 意义上的词边界
// （左右一侧是词字符、另一侧不是；越界那侧算非词字符）。
func isPythonBoundary(text string, pos int) bool {
	left := runeAt(text, pos, -1)
	right := runeAt(text, pos, 1)
	return isPythonWord(left) != isPythonWord(right)
}

func runeAt(text string, pos int, direction int) rune {
	if direction < 0 {
		if pos <= 0 {
			return 0
		}
		r, _ := utf8.DecodeLastRuneInString(text[:pos])
		return r
	}
	if pos >= len(text) {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(text[pos:])
	return r
}

// isPythonWord 是 Python `\w` 的判定：Unicode 字母/数字 + 下划线（0 表示越界 → 非词字符）。
func isPythonWord(r rune) bool {
	if r == 0 {
		return false
	}
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
