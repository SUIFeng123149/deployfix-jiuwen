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

// isASCII 复刻 `str.isascii()`（全部码位 < 128）。
func isASCII(text string) bool {
	for _, char := range text {
		if char > 127 {
			return false
		}
	}
	return true
}

// Validate 复刻 `validate_templates`：注册表自检 —— key 唯一、别名（含 key）全局唯一且不过短、
// 跨模板不允许子串包含。
//
// 跨模板子串包含是误命中的根因（`缓存` 属于 A、`缓存服务` 属于 B 时无法稳定判定），
// 参考实现直接拦在**导入期** —— 宁可启动报错，也不要在用户机器上静默选错组件。
//
// **逐字照抄**四条报错文案（用户/接手者看得见的那一半）。
func (r *Registry) Validate() error {
	aliases := map[string]string{} // probe → owner key
	order := []string{}            // 别名的插入序（Python dict 顺序，决定"先报哪个错"）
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

// ExactHit 复刻 `_exact_hit`：ASCII 别名按**词边界**匹配（"db" 不能命中 "mongodb"）；
// CJK 别名用子串（无词边界可依）。
//
// `text` 必须是**已经 lower() 过**的（调用方负责，与参考实现一致）。
func ExactHit(text, alias string) bool {
	if isASCII(alias) {
		return wordBoundaryHit(text, alias)
	}
	return strings.Contains(text, alias)
}

// wordBoundaryHit 是 `re.search(r"(?<![a-z0-9])alias(?![a-z0-9])", text)` 的手写版。
//
// 为什么手写：**RE2（Go 的 regexp）没有 lookbehind**（§12.11 的 `urls.go` 也为同一件事手写过）。
// 判定按**字节**做：ASCII 别名的边界只可能是 ASCII 字符，而 UTF-8 的后续字节都 ≥ 0x80，
// 于是"前一个字节不是 [a-z0-9]"对 CJK 邻居同样成立。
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

// lowerAlnumByte 判断给定下标处的字节是不是 `[a-z0-9]`（越界 → false）。
func lowerAlnumByte(text string, index int) bool {
	if index < 0 || index >= len(text) {
		return false
	}
	char := text[index]
	return (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9')
}

// Match 复刻 `match_templates`：返回全部命中的模板（**按得分降序**）。
//
// 只做**词边界/子串**匹配，不做模糊子串兜底 —— 否则短别名会污染无关词
// （参考实现实测：别名 `db` 会命中 `mongodb`/`db2`）。同模板多个别名只保留最高分，
// 末尾按 `(-score, template.key)` 排序（分数相同时按 key 升序，是**确定性**的）。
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

// Find 复刻 `find_template`（最长别名优先 → 就是得分最高的那个）。
func (r *Registry) Find(text string) *Template {
	matches := r.Match(text)
	if len(matches) == 0 {
		return nil
	}
	return matches[0].Template
}
