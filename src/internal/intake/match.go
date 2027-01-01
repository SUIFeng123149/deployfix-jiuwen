package intake

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/pytext"
)

// 别名下限：ASCII 至少 3 字符（`db`/`go`/`io` 这类会污染无关词），CJK 至少 2 字符。
const (
	MinASCIIAlias = 3
	MinCJKAlias   = 2
)

func isASCII(text string) bool {
	for _, char := range text {
		if char > 127 {
			return false
		}
	}
	return true
}

func (r *Registry) Validate() error {
	aliases := map[string]string{}
	order := []string{} // 别名的插入序（Python dict 顺序，决定"先报哪个错"）
	keys := map[string]bool{}
	for _, tpl := range r.templates {
		if keys[tpl.Key] {
			return &TemplateError{Message: "模板 key 重复: " + tpl.Key}
		}
		keys[tpl.Key] = true
		for _, alias := range tpl.AllAliases() {
			probe := strings.ToLower(strings.TrimSpace(alias))
			if probe == "" {
				return &TemplateError{Message: "模板 " + tpl.Key + " 有空别名"}
			}
			minimum := MinCJKAlias
			if isASCII(probe) {
				minimum = MinASCIIAlias
			}
			if utf8.RuneCountInString(probe) < minimum {
				return &TemplateError{Message: "模板 " + tpl.Key + " 的别名 " +
					pytext.Repr(alias) + " 过短（" + strconv.Itoa(minimum) +
					" 字符起），容易命中无关词，请改用更具体的写法"}
			}
			if owner, seen := aliases[probe]; seen && owner != tpl.Key {
				return &TemplateError{Message: "别名冲突: " + pytext.Repr(alias) +
					" 同时属于 " + owner + " 与 " + tpl.Key}
			}
			if _, seen := aliases[probe]; !seen {
				order = append(order, probe)
			}
			aliases[probe] = tpl.Key
		}
	}
	for _, left := range order {
		leftKey := aliases[left]
		for _, right := range order {
			rightKey := aliases[right]
			if left != right && leftKey != rightKey && strings.Contains(right, left) {
				return &TemplateError{Message: "别名包含冲突: " + pytext.Repr(left) + "(" +
					leftKey + ") 是 " + pytext.Repr(right) + "(" + rightKey +
					") 的子串，匹配结果将不可预测"}
			}
		}
	}
	return nil
}

func ExactHit(text, alias string) bool {
	if isASCII(alias) {
		return wordBoundaryHit(text, alias)
	}
	return strings.Contains(text, alias)
}

func wordBoundaryHit(text, alias string) bool {
	if alias == "" {
		return false
	}
	start := 0
	for {
		index := strings.Index(text[start:], alias)
		if index < 0 {
			return false
		}
		position := start + index
		end := position + len(alias)
		if !lowerAlnumByte(text, position-1) && !lowerAlnumByte(text, end) {
			return true
		}
		start = position + 1
	}
}

func lowerAlnumByte(text string, index int) bool {
	if index < 0 || index >= len(text) {
		return false
	}
	char := text[index]
	return (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9')
}

func (r *Registry) Match(text string) []*TemplateMatch {
	low := strings.ToLower(text)
	best := map[string]*TemplateMatch{}
	for _, tpl := range r.templates {
		for _, alias := range tpl.AllAliases() {
			probe := strings.ToLower(alias)
			if !ExactHit(low, probe) {
				continue
			}
			length := utf8.RuneCountInString(probe)
			score := 100 + length
			if !isASCII(probe) {
				score = 100 + length*2
			}
			if current, seen := best[tpl.Key]; !seen || score > current.Score {
				best[tpl.Key] = &TemplateMatch{Template: tpl, Alias: alias, Score: score}
			}
		}
	}
	matches := make([]*TemplateMatch, 0, len(best))
	for _, match := range best {
		matches = append(matches, match)
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		return matches[i].Template.Key < matches[j].Template.Key
	})
	return matches
}

func (r *Registry) Find(text string) *Template {
	matches := r.Match(text)
	if len(matches) == 0 {
		return nil
	}
	return matches[0].Template
}
