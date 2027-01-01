package known

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"deployfix/src/internal/pytext"
)

//go:embed issues.json
var issuesJSON string

type Group struct {
	Key   string
	Value string
}

// Issue 是一条已知故障模式（字段与 Python 的 KnownIssue 一一对应）。
type Issue struct {
	Key      string   `json:"key"`
	Title    string   `json:"title"`
	Scope    string   `json:"scope"` // Scopes 的键
	Signals  []string `json:"signals"`
	Meaning  string   `json:"meaning"`
	Evidence []string `json:"evidence"`
	Fixes    []string `json:"fixes"`
	Verify   []string `json:"verify"`
	Notes    string   `json:"notes"`

	patterns []*regexp.Regexp // 与 Signals 同下标（Python 侧是惰性编译的 patterns()）
	names    [][]string       // 每条信号的命名捕获顺序
}

// Scope 是归因类别：决定「能不能改项目 + 算不算修好」。
type Scope struct {
	Key   string
	Label string
}

// IssueMatch 是一次命中（对应 Python 的 `IssueMatch`）。
type IssueMatch struct {
	Issue  *Issue
	Score  int // 命中的 signature 数
	Line   string
	Groups []Group
}

// dataPayload 是 issues.json 的形状。
type dataPayload struct {
	Note              string     `json:"note"`
	Scopes            [][]string `json:"scopes"`
	Issues            []*Issue   `json:"issues"`
	EvidenceChecklist []string   `json:"evidence_checklist"`
}

var (
	payload  dataPayload
	scopes   []Scope
	scopesBy = map[string]string{}
	issues   []*Issue
)

func init() {
	if err := load(); err != nil {
		panic("known: 内嵌的 issues.json 坏了：" + err.Error())
	}
}

func load() error {
	if err := json.Unmarshal([]byte(issuesJSON), &payload); err != nil {
		return err
	}
	for _, pair := range payload.Scopes {
		if len(pair) != 2 {
			return fmt.Errorf("scopes 的每一项都应该是 [key, label]，得到 %v", pair)
		}
		scopes = append(scopes, Scope{Key: pair[0], Label: pair[1]})
		scopesBy[pair[0]] = pair[1]
	}
	for _, issue := range payload.Issues {
		patterns, err := compilePatterns(issue.Signals)
		if err != nil {
			return fmt.Errorf("%s: %w", issue.Key, err)
		}
		issue.patterns = patterns
		issue.names = make([][]string, len(patterns))
		for i, compiled := range patterns {
			issue.names[i] = compiled.SubexpNames()
		}
	}
	issues = payload.Issues
	return nil
}

func IssuesJSON() string { return issuesJSON }

// Issues 返回全部模式（声明序）。
func Issues() []*Issue { return issues }

// Scopes 返回归因类别（声明序）。
func Scopes() []Scope { return scopes }

// ScopeLabel 对应 Python 的 `SCOPES.get(scope, scope)`（未知类别原样返回）。
func ScopeLabel(scope string) string {
	if label, ok := scopesBy[scope]; ok {
		return label
	}
	return scope
}

// EvidenceChecklistRaw 是未命中时的取证清单条目（数据本体）。
func EvidenceChecklistRaw() []string { return payload.EvidenceChecklist }

func firstHit(text string, issue *Issue) (int, string, []Group) {
	score := 0
	line := ""
	var groups []Group
	for index, pattern := range issue.patterns {
		loc := pattern.FindStringSubmatchIndex(text)
		if loc == nil {
			continue
		}
		score++
		if line == "" {
			// Python: start = text.rfind("\n", 0, m.start()) + 1
			start := strings.LastIndex(text[:loc[0]], "\n") + 1
			end := len(text)
			if found := strings.Index(text[loc[1]:], "\n"); found >= 0 {
				end = loc[1] + found
			}
			line = pytext.TruncateRunes(strings.TrimSpace(text[start:end]), 300)
			for i, name := range issue.names[index] {
				if i == 0 || name == "" || loc[2*i] < 0 {
					continue
				}
				if value := text[loc[2*i]:loc[2*i+1]]; value != "" {
					groups = append(groups, Group{Key: name, Value: value})
				}
			}
		}
	}
	return score, line, groups
}

// Match 在文本（日志/响应体/命令输出）里匹配已知模式，按命中强度排序。
//
// limit <= 0 时按 Python 的 `max(1, limit)` 取 1 条。
func Match(text string, limit int) []IssueMatch {
	if strings.TrimSpace(text) == "" {
		return []IssueMatch{}
	}
	found := []IssueMatch{}
	for _, issue := range issues {
		score, line, groups := firstHit(text, issue)
		if score > 0 {
			found = append(found, IssueMatch{Issue: issue, Score: score, Line: line, Groups: groups})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].Score > found[j].Score })
	if limit < 1 {
		limit = 1
	}
	if len(found) > limit {
		found = found[:limit]
	}
	return found
}

// Catalog 模式清单（供 UI/文档/测试）：key/标题/类别/信号数。
func Catalog() []map[string]any {
	out := make([]map[string]any, 0, len(issues))
	for _, issue := range issues {
		out = append(out, map[string]any{
			"key": issue.Key, "title": issue.Title, "scope": issue.Scope,
			"scope_label": ScopeLabel(issue.Scope), "signals": len(issue.Signals),
		})
	}
	return out
}

// EvidenceChecklist 未命中时的取证清单（带序号与缩进）。
func EvidenceChecklist() string {
	lines := make([]string, 0, len(payload.EvidenceChecklist))
	for i, item := range payload.EvidenceChecklist {
		lines = append(lines, fmt.Sprintf("  %d. %s", i+1, item))
	}
	return strings.Join(lines, "\n")
}

func RenderChecklist(reason string) string {
	head := "未命中已知模式"
	if reason != "" {
		head += "（" + reason + "）"
	}
	return head + " —— **这不代表没问题**，只代表库里没有现成条目。按下面清单补齐证据后再下结论：\n" +
		EvidenceChecklist()
}

// RenderOne 渲染一次命中（对应 Python 的 `_render_one`）。
func RenderOne(m IssueMatch, index int) string {
	issue := m.Issue
	out := []string{
		fmt.Sprintf("### 命中 %d：%s", index, issue.Title),
		"- 类别：" + ScopeLabel(issue.Scope),
		"- 判定：" + issue.Meaning,
		"- 命中原文：" + orNoLine(m.Line),
	}
	if len(m.Groups) > 0 {
		pairs := make([]string, 0, len(m.Groups))
		for _, group := range m.Groups {
			pairs = append(pairs, group.Key+"="+group.Value)
		}
		out = append(out, "- 关键取值："+strings.Join(pairs, "；"))
	}
	out = append(out, "- 定论前补齐证据：")
	for i, item := range issue.Evidence {
		out = append(out, fmt.Sprintf("    %d. %s", i+1, item))
	}
	out = append(out, "- 最小修复（按序）：")
	for i, item := range issue.Fixes {
		out = append(out, fmt.Sprintf("    %d. %s", i+1, item))
	}
	out = append(out, "- 验证（修好没修好看这个）：")
	for _, item := range issue.Verify {
		out = append(out, "    - "+item)
	}
	if issue.Notes != "" {
		out = append(out, "- 参考案例："+issue.Notes)
	}
	return strings.Join(out, "\n")
}

func Render(matches []IssueMatch, text string) string {
	if len(matches) == 0 {
		return RenderChecklist("")
	}
	parts := []string{fmt.Sprintf("命中 %d 个已知模式（按命中强度排序）：", len(matches))}
	for i, match := range matches {
		parts = append(parts, RenderOne(match, i+1))
	}
	if text != "" {
		low := strings.ToLower(text)
		if strings.Contains(low, "circular view path") && !strings.Contains(low, "internalresourceview") {
			parts = append(parts, "提示：只看到 Circular view path 而没有 InternalResourceView 栈时，"+
				"仍需确认异常确由通用转发解析器抛出（否则可能是模板自身报错）。")
		}
	}
	matched := map[string]bool{}
	for _, match := range matches {
		matched[match.Issue.Key] = true
	}
	other := []string{}
	for _, issue := range issues {
		if !matched[issue.Key] {
			other = append(other, issue.Key)
		}
	}
	if len(other) > 0 {
		head := other
		if len(head) > 6 {
			head = head[:6]
		}
		parts = append(parts, "（库内其它模式，如需比对可再查："+strings.Join(head, "、")+" …）")
	}
	return strings.Join(parts, "\n")
}

func orNoLine(line string) string {
	if line == "" {
		return "（无单行上下文）"
	}
	return line
}
