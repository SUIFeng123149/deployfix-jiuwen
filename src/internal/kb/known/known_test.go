package known

import (
	"strings"
	"testing"
)

// 包内单测：金标钉"与参考实现一样"，这里钉**翻译器与聚合逻辑的边界**。

func TestPyPatternToRE2RejectsUnsupported(t *testing.T) {
	cases := []string{
		`a\bb`, // 中间的 \b：没有 lookaround，必须人工确认
		`[\W]`, // 类内取反无法表达
		`[\S]`, // 同上
		`[\D]`, // 同上
		`[\b]`, // 类内的 \b 是退格，含义不同
	}
	for _, src := range cases {
		if _, err := pyPatternToRE2(src); err == nil {
			t.Errorf("%q 应该报错（不能在中间/类内静默翻译），却通过了", src)
		}
	}
}

func TestPyPatternToRE2Translations(t *testing.T) {
	cases := []struct{ src, want string }{
		{`\w+`, `(?im)[\p{L}\p{N}_]+`},
		{`[\w-]+`, `(?im)[\p{L}\p{N}_-]+`},
		{`[^\s:]+`, `(?im)[^` + pySpaceClassInner + `:]+`},
		{`\d\d`, `(?im)\p{Nd}\p{Nd}`},
		{`Killed\b`, `(?im)Killed` + trailBoundary},
		{`\b502 Bad Gateway\b`, `(?im)` + leadBoundary + `502 Bad Gateway` + trailBoundary},
		{`bind\(\) to .* failed`, `(?im)bind\(\) to .* failed`},
	}
	for _, c := range cases {
		got, err := pyPatternToRE2(c.src)
		if err != nil {
			t.Errorf("pyPatternToRE2(%q) 报错：%v", c.src, err)
			continue
		}
		if got != c.want {
			t.Errorf("pyPatternToRE2(%q)\n  got  %q\n  want %q", c.src, got, c.want)
		}
	}
}

// 类首的 `]` 是字面量（`[^]]`）—— 第一版没处理会让整个类提前闭合。
func TestPyPatternToRE2ClassWithLeadingBracket(t *testing.T) {
	got, err := pyPatternToRE2(`[^]]+\w`)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got != `(?im)[^]]+[\p{L}\p{N}_]` {
		t.Fatalf("类首的 ] 处理错了：%q", got)
	}
	compiled, err := compilePatterns([]string{`[^]]+`})
	if err != nil {
		t.Fatalf("编译失败：%v", err)
	}
	if !compiled[0].MatchString("abc]") {
		t.Error("[^]]+ 应该能匹配到 ] 之前")
	}
}

// `.ps1` 之类的边界与 Python 语义：`\w` 必须认 CJK（否则中文 flag 捕获不到）。
func TestWordClassIsUnicode(t *testing.T) {
	patterns, err := compilePatterns([]string{`unknown shorthand flag: '(?P<flag>[\w-]+)' in -`})
	if err != nil {
		t.Fatalf("编译失败：%v", err)
	}
	loc := patterns[0].FindStringSubmatchIndex("unknown shorthand flag: '中文标志' in -x")
	if loc == nil {
		t.Fatal("没匹配到（\\w 的 Unicode 语义丢了）")
	}
	if got := "unknown shorthand flag: '中文标志' in -x"[loc[2]:loc[3]]; got != "中文标志" {
		t.Fatalf("捕获值应为中文标志，得到 %q", got)
	}
}

func TestMatchLimitAndEmptyInput(t *testing.T) {
	text := "docker: 'compose' is not a docker command\nNo such container: app"
	if got := Match(text, 1); len(got) != 1 {
		t.Errorf("limit=1 应只回 1 条，得到 %d", len(got))
	}
	if got := Match(text, 0); len(got) != 1 {
		t.Errorf("limit=0 按 Python 的 max(1, limit) 应回 1 条，得到 %d", len(got))
	}
	if got := Match("   \n\t ", 3); len(got) != 0 {
		t.Errorf("空白输入应回空，得到 %d 条", len(got))
	}
	if got := Match("", 3); got == nil || len(got) != 0 {
		t.Error("空输入应回空切片（不是 nil）")
	}
	if got := Match(text, 99); len(got) < 2 {
		t.Errorf("limit 大于命中数时应全回，得到 %d", len(got))
	}
}

// 同分时保持**声明序**（Python 的 sort 是稳定的）。
func TestMatchIsStableOnTies(t *testing.T) {
	text := "docker: 'compose' is not a docker command\n日志命令无输出"
	matches := Match(text, 3)
	if len(matches) != 2 {
		t.Fatalf("应命中两条，得到 %d", len(matches))
	}
	if matches[0].Issue.Key != "compose_command_form" || matches[1].Issue.Key != "logs_empty_but_running" {
		t.Fatalf("同分时应保持声明序，得到 %s / %s",
			matches[0].Issue.Key, matches[1].Issue.Key)
	}
}

func TestCatalogAndScopesAreConsistent(t *testing.T) {
	issues := Issues()
	if len(issues) != 13 {
		t.Fatalf("模式库应有 13 条，得到 %d", len(issues))
	}
	seen := map[string]bool{}
	for _, issue := range issues {
		if seen[issue.Key] {
			t.Errorf("key 重复：%s", issue.Key)
		}
		seen[issue.Key] = true
		if len(issue.Signals) == 0 || len(issue.Evidence) == 0 || len(issue.Fixes) == 0 ||
			len(issue.Verify) == 0 {
			t.Errorf("%s 缺字段（signals/evidence/fixes/verify 都不能为空）", issue.Key)
		}
		if ScopeLabel(issue.Scope) == issue.Scope && !knownScope(issue.Scope) {
			t.Errorf("%s 的 scope 不在 SCOPES 里：%q", issue.Key, issue.Scope)
		}
		// 数据里的信号必须真的能编译（翻译器坏了要在这里就炸）
		if _, err := compilePatterns(issue.Signals); err != nil {
			t.Errorf("%s 的信号编译失败：%v", issue.Key, err)
		}
	}
	if got := Catalog(); len(got) != len(issues) {
		t.Errorf("catalog 条数不对：%d", len(got))
	}
	if ScopeLabel("nope") != "nope" {
		t.Error("未知类别应原样返回（Python 的 SCOPES.get(scope, scope)）")
	}
}

func knownScope(key string) bool {
	for _, scope := range Scopes() {
		if scope.Key == key {
			return true
		}
	}
	return false
}

func TestRenderEmptySaysNotFine(t *testing.T) {
	text := Render(nil, "")
	if !strings.Contains(text, "这不代表没问题") {
		t.Errorf("未命中时必须说清『不代表没问题』：%q", text)
	}
	if !strings.Contains(text, "证据") {
		t.Errorf("未命中时必须给取证清单：%q", text)
	}
	if got := RenderChecklist("没有可用的日志"); !strings.Contains(got, "（没有可用的日志）") {
		t.Errorf("reason 应该拼进标题：%q", got)
	}
}

// 渲染里的"其它模式"只列 6 个 key（Python 的 `other[:6]`）。
func TestRenderListsAtMostSixOthers(t *testing.T) {
	matches := Match("docker: 'compose' is not a docker command", 3)
	text := Render(matches, "")
	line := ""
	for _, candidate := range strings.Split(text, "\n") {
		if strings.Contains(candidate, "库内其它模式") {
			line = candidate
		}
	}
	if line == "" {
		t.Fatal("没有『库内其它模式』那一行")
	}
	if got := strings.Count(line, "、"); got != 5 {
		t.Errorf("应列 6 个 key（5 个顿号），得到 %d：%s", got, line)
	}
}
