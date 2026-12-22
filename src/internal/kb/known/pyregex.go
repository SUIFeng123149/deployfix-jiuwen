package known

import (
	"fmt"
	"regexp"
	"strings"
)

// Python 的 `re` 与 RE2 的**语义差**必须显式补上（docs/dev/go-architecture.md §10.4 第 14 条 ——
// 同一个坑 errs、shellenv 之后**第三次**踩，所以这次收在一个函数里，且**遇未知就报错**）：
//
//	\w  → [\p{L}\p{N}_]     Python 的 \w 是 Unicode（含 CJK），Go 的只有 ASCII
//	\W  → [^\p{L}\p{N}_]
//	\d  → \p{Nd}            Python 的 \d 也认非 ASCII 数字
//	\D  → [^\p{Nd}]
//	\s  → PySpaceClass      Python str 模式的 \s == str.isspace()（含 U+00A0/U+3000…）
//	\b  → 只在**整串首尾**支持（见下），其它位置直接报错
//
// `\b` 的处理：RE2 没有 lookaround，但这里只问"存不存在匹配"，所以把边界写成
// "吃掉一个非词字符或行首/行尾"是等价的。两个细节必须照抄：
//   - 字符类里**排除 `\n`**：否则被消费掉的换行会让 `firstHit` 的"取首个命中行"算错一行
//     （`^`/`$` 在 MULTILINE 下已覆盖紧邻换行的情形，且是零宽 → start/end 与 Python 一致）；
//   - 只支持整串首尾的 `\b`：中间位置（如 `a\bb`）需要人工确认等价写法，这里**报错**而不是猜 ——
//     数据（issues.json）变了会立刻炸，不会静默漏匹配。

const pySpaceClassInner = `\t\n\v\f\r \x{001c}-\x{001f}\x{0085}\x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`

// PySpaceClass 是 Python `\s`（str 模式）的等价字符类（诊断/复用）。
const PySpaceClass = "[" + pySpaceClassInner + "]"

const (
	wordClass     = `[\p{L}\p{N}_]`
	notWordNoNl   = `[^\p{L}\p{N}_\n]`
	leadBoundary  = `(?:^|` + notWordNoNl + `)`
	trailBoundary = `(?:` + notWordNoNl + `|$)`
)

// pyPatternToRE2 把 issues.json 里的 Python 正则翻成 RE2（含大小写不敏感 + 多行）。
//
// **必须区分"在字符类里面 / 外面"**（第一版没区分，`[\w-]` 被译成 `[[\p{L}\p{N}_]-]` 直接废掉，
// 金标当场抓出 `compose_shorthand_flag` / `path_missing` 两条）：类内的 `\w`/`\s` 只能展开成
// **类的内容**，不能带方括号；类内的 `\W`/`\S`/`\D`（取反）与 `\b` 无法表达 → **报错**，
// 让数据变更暴露出来而不是静默失配。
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

// compilePatterns 编译一条模式的全部信号（失败即报错 —— 数据是 embed 的，坏了要立刻知道）。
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
