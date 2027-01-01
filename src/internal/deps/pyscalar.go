package deps

import "regexp"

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
