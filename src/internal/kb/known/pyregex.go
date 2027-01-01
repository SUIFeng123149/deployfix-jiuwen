package known

import (
	"fmt"
	"regexp"
	"strings"
)

const pySpaceClassInner = `\t\n\v\f\r \x{001c}-\x{001f}\x{0085}\x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`

const PySpaceClass = "[" + pySpaceClassInner + "]"

const (
	wordClass     = `[\p{L}\p{N}_]`
	notWordNoNl   = `[^\p{L}\p{N}_\n]`
	leadBoundary  = `(?:^|` + notWordNoNl + `)`
	trailBoundary = `(?:` + notWordNoNl + `|$)`
)

func pyPatternToRE2(src string) (string, error) {
	runes := []rune(src)
	var out strings.Builder
	inClass := false
	classStart := -1
	for i := 0; i < len(runes); i++ {
		char := runes[i]
		if char == '\\' && i+1 < len(runes) {
			next := runes[i+1]
			switch next {
			case 'w':
				if inClass {
					out.WriteString(`\p{L}\p{N}_`)
				} else {
					out.WriteString(wordClass)
				}
			case 'W':
				if inClass {
					return "", fmt.Errorf("模式 %q：字符类里的 \\W 无法用 RE2 表达，请人工改写", src)
				}
				out.WriteString(`[^\p{L}\p{N}_]`)
			case 'd':
				out.WriteString(`\p{Nd}`) // 类内类外都合法
			case 'D':
				if inClass {
					return "", fmt.Errorf("模式 %q：字符类里的 \\D 无法用 RE2 表达，请人工改写", src)
				}
				out.WriteString(`[^\p{Nd}]`)
			case 's':
				if inClass {
					out.WriteString(pySpaceClassInner)
				} else {
					out.WriteString(PySpaceClass)
				}
			case 'S':
				if inClass {
					return "", fmt.Errorf("模式 %q：字符类里的 \\S 无法用 RE2 表达，请人工改写", src)
				}
				out.WriteString(`[^` + pySpaceClassInner + `]`)
			case 'b':
				if inClass {
					return "", fmt.Errorf("模式 %q：字符类里的 \\b（退格）与 Python 的词边界含义不同，"+
						"必须人工确认", src)
				}
				switch {
				case i == 0:
					out.WriteString(leadBoundary)
				case i+2 == len(runes):
					out.WriteString(trailBoundary)
				default:
					return "", fmt.Errorf("模式 %q 里的 \\b 不在整串首尾：需要人工确认 RE2 等价写法"+
						"（不能在中间静默翻译）", src)
				}
			default:
				out.WriteRune(char)
				out.WriteRune(next)
			}
			i++
			continue
		}
		switch {
		case char == '[' && !inClass:
			inClass = true
			classStart = i
		case char == ']' && inClass:
			// 类首的 `]` 是字面量（`[]]`、`[^]]`）
			literal := i == classStart+1 || (i == classStart+2 && runes[classStart+1] == '^')
			if !literal {
				inClass = false
			}
		}
		out.WriteRune(char)
	}
	// Python 侧是 re.IGNORECASE | re.MULTILINE
	return "(?im)" + out.String(), nil
}

func compilePatterns(signals []string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(signals))
	for _, src := range signals {
		translated, err := pyPatternToRE2(src)
		if err != nil {
			return nil, err
		}
		compiled, err := regexp.Compile(translated)
		if err != nil {
			return nil, fmt.Errorf("编译模式 %q（译成 %q）失败：%w", src, translated, err)
		}
		out = append(out, compiled)
	}
	return out, nil
}
