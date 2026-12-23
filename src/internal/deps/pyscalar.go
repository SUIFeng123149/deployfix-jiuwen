package deps

// 标量的"隐式类型解析"与 `analyze_scalar` —— PyYAML `resolver.py` + `emitter.py` 的逐条移植。
//
// **为什么不能凭直觉加引号**：`yaml.safe_dump` 决定标量风味的唯一依据是
// "plain 形式会不会被**隐式解析器**解析成别的类型"（`implicit[0]`）——
// 所以 `'123456'`、`'false'`、`'.inf'`、`'2024-01-01'`、`'1:30'` 全都要加引号，
// 而 `'Y'`、`'n'`、`'1e3'`、`'0o17'`、`'nan'`、`'?x'` **不加**（PyYAML 的 YAML 1.1 解析器
// 在这四处比"看起来像什么"要窄）。这一档差别会**直接改变落盘的 compose 文件**。

import "regexp"

// pyResolverPatterns 是 PyYAML `Resolver.add_implicit_resolver(...)` 注册的**全部**隐式解析器
// （顺序与 `resolver.py` 一致：bool / float / int / merge / null / timestamp / value / yaml）。
//
// 只要**任意一条**命中，plain 形式就会被解析成非字符串 → `implicit[0]` 为假 → 必须加引号。
// （PyYAML 按首字符分桶，但每条正则的首字符集都是它全部可能匹配的首字符的超集，
// 所以"直接逐条 match"与"按桶 match"结果相同。）
//
// **登记在案**：Python 的 `$` 也能匹配"结尾换行前"，Go 的 RE2 用 `\z` 只匹配串尾。
// 本层的值里只有多行字符串会带尾部换行，而多行字符串的 `line_breaks` 已经让 plain 出局
// （见 `analyzeScalar`），所以这一处不影响任何判据。
var pyResolverPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^(?:yes|Yes|YES|no|No|NO|true|True|TRUE|false|False|FALSE|on|On|ON|off|Off|OFF)\z`),
	regexp.MustCompile(`^(?:[-+]?(?:[0-9][0-9_]*)\.[0-9_]*(?:[eE][-+][0-9]+)?|\.[0-9][0-9_]*(?:[eE][-+][0-9]+)?|[-+]?[0-9][0-9_]*(?::[0-5]?[0-9])+\.[0-9_]*|[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN))\z`),
	regexp.MustCompile(`^(?:[-+]?0b[0-1_]+|[-+]?0[0-7_]+|[-+]?(?:0|[1-9][0-9_]*)|[-+]?0x[0-9a-fA-F_]+|[-+]?[1-9][0-9_]*(?::[0-5]?[0-9])+)\z`),
	regexp.MustCompile(`^(?:<<)\z`),
	regexp.MustCompile(`^(?:~|null|Null|NULL|)\z`),
	regexp.MustCompile(`^(?:[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]|[0-9][0-9][0-9][0-9]-[0-9][0-9]?-[0-9][0-9]?(?:[Tt]|[ \t]+)[0-9][0-9]?:[0-9][0-9]:[0-9][0-9](?:\.[0-9]*)?(?:[ \t]*(?:Z|[-+][0-9][0-9]?(?::[0-9][0-9])?))?)\z`),
	regexp.MustCompile(`^(?:=)\z`),
	regexp.MustCompile(`^(?:!|&|\*)\z`),
}

// resolvesNonStr 复刻 `Resolver.resolve(ScalarNode, value, (True, False)) != str`
// —— 也就是"这个 plain 形式会被 YAML 隐式解析成别的类型吗"。
func resolvesNonStr(value string) bool {
	for _, pattern := range pyResolverPatterns {
		if pattern.MatchString(value) {
			return true
		}
	}
	return false
}

// scalarAnalysis 是 `Emitter.analyze_scalar` 的结论（本层只需要用到四个 allow 标志）。
type scalarAnalysis struct {
	empty             bool
	multiline         bool
	allowFlowPlain    bool
	allowBlockPlain   bool
	allowSingleQuoted bool
	allowDoubleQuoted bool
	allowBlock        bool
}

// analyzeScalar 复刻 `Emitter.analyze_scalar`（`allow_unicode=True`）。
//
// 四件事逐条照抄：
//  1. **首/尾的空白与换行**都会让 plain 出局（`leading_space` / `trailing_space` / …）；
//  2. **开头是指示符**（`#,[]{}&*!|>'"%@\“ 以及"`?`/`:`/`-` 后面跟空白"）让 plain 出局；
//  3. **串里出现换行**（`line_breaks`）也让 plain 出局 —— "plain 标量永不写多行"；
//  4. `break_space`（换行后跟空格）连**单引号**都出局，只剩双引号。
func analyzeScalar(scalar string, allowUnicode bool) scalarAnalysis {
	if scalar == "" {
		return scalarAnalysis{empty: true, allowBlockPlain: true,
			allowSingleQuoted: true, allowDoubleQuoted: true, allowBlock: true}
	}
	runes := []rune(scalar)
	length := len(runes)

	blockIndicators := false
	flowIndicators := false
	lineBreaks := false
	specialCharacters := false

	leadingSpace := false
	leadingBreak := false
	trailingSpace := false
	trailingBreak := false
	breakSpace := false
	spaceBreak := false

	if hasPrefixRunes(runes, "---") || hasPrefixRunes(runes, "...") {
		blockIndicators = true
		flowIndicators = true
	}

	precededByWhitespace := true
	followedByWhitespace := length == 1 || isYPyWhitespace(runes[1])
	previousSpace := false
	previousBreak := false

	index := 0
	for index < length {
		ch := runes[index]
		if index == 0 {
			if isAnyRune(ch, "#,[]{}&*!|>'\"%@`") {
				flowIndicators = true
				blockIndicators = true
			}
			if ch == '?' || ch == ':' {
				flowIndicators = true
				if followedByWhitespace {
					blockIndicators = true
				}
			}
			if ch == '-' && followedByWhitespace {
				flowIndicators = true
				blockIndicators = true
			}
		} else {
			if isAnyRune(ch, ",?[]{}") {
				flowIndicators = true
			}
			if ch == ':' {
				flowIndicators = true
				if followedByWhitespace {
					blockIndicators = true
				}
			}
			if ch == '#' && precededByWhitespace {
				flowIndicators = true
				blockIndicators = true
			}
		}

		if isBreak(ch) {
			lineBreaks = true
		}
		if !(ch == '\n' || (ch >= 0x20 && ch <= 0x7E)) {
			if (ch == 0x85 || (ch >= 0xA0 && ch <= 0xD7FF) ||
				(ch >= 0xE000 && ch <= 0xFFFD) ||
				(ch >= 0x10000 && ch < 0x10FFFF)) && ch != 0xFEFF {
				if !allowUnicode {
					specialCharacters = true
				}
			} else {
				specialCharacters = true
			}
		}

		if ch == ' ' {
			if index == 0 {
				leadingSpace = true
			}
			if index == length-1 {
				trailingSpace = true
			}
			if previousBreak {
				breakSpace = true
			}
			previousSpace = true
			previousBreak = false
		} else if isBreak(ch) {
			if index == 0 {
				leadingBreak = true
			}
			if index == length-1 {
				trailingBreak = true
			}
			if previousSpace {
				spaceBreak = true
			}
			previousSpace = false
			previousBreak = true
		} else {
			previousSpace = false
			previousBreak = false
		}

		index++
		precededByWhitespace = isYPyWhitespace(ch)
		followedByWhitespace = index+1 >= length || isYPyWhitespace(runes[index+1])
	}

	allowFlowPlain := true
	allowBlockPlain := true
	allowSingleQuoted := true
	allowDoubleQuoted := true
	allowBlock := true

	if leadingSpace || leadingBreak || trailingSpace || trailingBreak {
		allowFlowPlain = false
		allowBlockPlain = false
	}
	if trailingSpace {
		allowBlock = false
	}
	if breakSpace {
		allowFlowPlain = false
		allowBlockPlain = false
		allowSingleQuoted = false
	}
	if spaceBreak || specialCharacters {
		allowFlowPlain = false
		allowBlockPlain = false
		allowSingleQuoted = false
		allowBlock = false
	}
	if lineBreaks {
		allowFlowPlain = false
		allowBlockPlain = false
	}
	if flowIndicators {
		allowFlowPlain = false
	}
	if blockIndicators {
		allowBlockPlain = false
	}

	return scalarAnalysis{
		empty:             false,
		multiline:         lineBreaks,
		allowFlowPlain:    allowFlowPlain,
		allowBlockPlain:   allowBlockPlain,
		allowSingleQuoted: allowSingleQuoted,
		allowDoubleQuoted: allowDoubleQuoted,
		allowBlock:        allowBlock,
	}
}

// isYPyWhitespace 是 `analyze_scalar` 里那个白名单 `'\0 \t\r\n\x85\u2028\u2029'`。
func isYPyWhitespace(ch rune) bool {
	switch ch {
	case 0x00, ' ', '\t', '\r', '\n', 0x85, 0x2028, 0x2029:
		return true
	}
	return false
}

func isAnyRune(ch rune, set string) bool {
	for _, candidate := range set {
		if candidate == ch {
			return true
		}
	}
	return false
}

func hasPrefixRunes(runes []rune, prefix string) bool {
	target := []rune(prefix)
	if len(runes) < len(target) {
		return false
	}
	for index, ch := range target {
		if runes[index] != ch {
			return false
		}
	}
	return true
}
