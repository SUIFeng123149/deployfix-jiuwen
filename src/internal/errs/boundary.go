package errs

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var boundaryCache = map[string]*regexp.Regexp{}

func compile(pattern string) *regexp.Regexp {
	if re, ok := boundaryCache[pattern]; ok {
		return re
	}
	re := regexp.MustCompile(pattern)
	boundaryCache[pattern] = re
	return re
}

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

func isPythonWord(r rune) bool {
	if r == 0 {
		return false
	}
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
