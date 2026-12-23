package known_test

import (
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/kb/known"
	"deployfix/src/internal/pyjson"
)

// 已知故障模式库金标对账（阶段二）。
//
// 两层判据：
//  1. **数据层**：`internal/kb/known/issues.json`（Go `//go:embed` 的那份）必须与参考实现
//     导出的**逐字节**相同（sha256 在 expected.json 里）—— 13 条模式的长文案是内容不是逻辑，
//     手抄必然漂移（⚠ v0.56.107 起比参考实现多第 13 条 `db_charset_double_encoded`，
//     它是有意追加的排障知识：参考实现冻结在 12 条，见 docs/dev/golden-snapshots.md §5.2）；
//  2. **行为层**：match / render / checklist 的输出**逐字**相同（它们直接进给 LLM 的提示词）。
func TestGoldenKnownIssues(t *testing.T) {
	cases, expected, err := golden.Load("known_issues")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("data_file", func(t *testing.T) {
		sha := golden.Str(expected, "data_sha256")
		if got := golden.Sha256Hex([]byte(known.IssuesJSON())); got != sha {
			t.Errorf("内嵌的 %s 与参考实现不一致（数据漂了）\n  参考: %s\n  Go  : %s",
				golden.Str(expected, "data_file"), sha, got)
		}
		if got, want := len([]byte(known.IssuesJSON())), golden.Int(expected, "data_bytes"); int64(got) != want {
			t.Errorf("数据字节数不一致：参考 %d，Go %d", want, got)
		}
	})

	t.Run("scopes", func(t *testing.T) {
		compareJSON(t, "scopes", scopesAny(known.Scopes()), golden.Value(expected, "scopes"))
	})

	t.Run("issues", func(t *testing.T) {
		compareJSON(t, "issues", issuesAny(known.Issues()), golden.Value(expected, "issues"))
	})

	t.Run("catalog", func(t *testing.T) {
		compareJSON(t, "catalog", catalogAny(known.Catalog()), golden.Value(expected, "catalog"))
	})

	t.Run("evidence_checklist", func(t *testing.T) {
		if got, want := known.EvidenceChecklist(), golden.Str(expected, "evidence_checklist"); got != want {
			t.Errorf("取证清单不一致\n  参考: %q\n  Go  : %q", want, got)
		}
	})

	t.Run("match", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "match"))
		for _, raw := range golden.Arr(cases, "match_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				matches := known.Match(golden.Str(c, "text"), limitOf(c))
				compareJSON(t, id, matchResult(matches), golden.Value(want, id))
			})
		}
	})

	t.Run("render", func(t *testing.T) {
		wantGroup := golden.Obj(golden.Value(expected, "render"))
		for _, raw := range golden.Arr(cases, "render_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				text := golden.Str(c, "text")
				matches := known.Match(text, limitOf(c))
				var got string
				if golden.Bool(c, "with_text") {
					got = known.Render(matches, text)
				} else {
					got = known.Render(matches, "")
				}
				want := rawString(golden.Value(wantGroup, id))
				if got != want {
					t.Errorf("渲染不一致\n  参考: %q\n  Go  : %q", want, got)
				}
			})
		}
	})

	t.Run("checklist", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "checklist"))
		for _, raw := range golden.Arr(cases, "checklist_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				got := known.RenderChecklist(golden.Str(c, "reason"))
				if got != rawString(golden.Value(want, id)) {
					t.Errorf("清单不一致\n  参考: %q\n  Go  : %q", rawString(golden.Value(want, id)), got)
				}
			})
		}
	})
}

// limitOf 复刻 regen 的 `case.get("limit", 3)`。
func limitOf(c *pyjson.Object) int {
	if golden.Has(c, "limit") {
		return int(golden.Int(c, "limit"))
	}
	return 3
}

// matchResult 复刻 regen 的 case_match 形状（groups 折成 [[k, v], ...] 保序）。
func matchResult(matches []known.IssueMatch) any {
	list := make([]any, 0, len(matches))
	for _, m := range matches {
		groups := make([]any, 0, len(m.Groups))
		for _, group := range m.Groups {
			groups = append(groups, []any{group.Key, group.Value})
		}
		list = append(list, map[string]any{
			"key": m.Issue.Key, "score": m.Score, "line": m.Line, "groups": groups,
		})
	}
	return map[string]any{"result": "ok", "matches": list}
}

func scopesAny(scopes []known.Scope) []any {
	out := make([]any, 0, len(scopes))
	for _, scope := range scopes {
		out = append(out, []any{scope.Key, scope.Label})
	}
	return out
}

func issuesAny(issues []*known.Issue) []any {
	out := make([]any, 0, len(issues))
	for _, issue := range issues {
		out = append(out, map[string]any{
			"key": issue.Key, "title": issue.Title, "scope": issue.Scope,
			"signals": strListAny(issue.Signals), "meaning": issue.Meaning,
			"evidence": strListAny(issue.Evidence), "fixes": strListAny(issue.Fixes),
			"verify": strListAny(issue.Verify), "notes": issue.Notes,
		})
	}
	return out
}

func catalogAny(items []map[string]any) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func strListAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func rawString(value any) string {
	text, _ := value.(string)
	return text
}

func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText != wantText {
		t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
	}
}
