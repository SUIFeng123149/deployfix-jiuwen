package shellenv_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/shellenv"
)

// Shell 语义分流金标对账（阶段二）。
//
// 这一层的输出**直接进 CreateProcess/execve**，所以判据是"与参考实现逐字相同"（§10.2 构造方向）。
// 平台判定全靠注入的 which 表 → 金标不依赖跑测试的机器装了什么。
//
// 两处归一（与 regen.py 一一对应）：临时目录 → `<TMP>`；Python 解释器 → `<PYTHON>`
// （Python 用 `sys.executable` 跑 `.py`，Go 用可注入的 `shellenv.SysExecutable` —— **有意差异**，
// 真实的解释器由宿主注入，见 docs/dev/go-architecture.md §10.1(i) 的说明）。
func TestGoldenShellenv(t *testing.T) {
	cases, expected, err := golden.Load("shellenv")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	shellenv.SysExecutable = "<PYTHON>"

	tmp := t.TempDir()
	fixtures := map[string]string{}
	for _, field := range golden.Obj(golden.Value(cases, "fixture_files")).Fields() {
		fixtures[field.Key] = mustString(field.Value)
		writeFixture(t, filepath.Join(tmp, field.Key), fixtures[field.Key])
	}

	got := buildGo(cases, tmp, fixtures)

	for _, group := range expectedKinds() {
		want := golden.Obj(golden.Value(expected, group))
		if want == nil {
			t.Errorf("expected.json 里没有分组 %q", group)
			continue
		}
		gotGroup, _ := got[group].(map[string]any)
		if gotGroup == nil {
			t.Errorf("Go 侧没有产出分组 %q", group)
			continue
		}
		keys := make([]string, 0, want.Len())
		for _, field := range want.Fields() {
			keys = append(keys, field.Key)
		}
		sort.Strings(keys)
		for _, id := range keys {
			t.Run(group+"/"+id, func(t *testing.T) {
				compareJSON(t, id, gotGroup[id], golden.Value(want, id))
			})
		}
		if len(gotGroup) != want.Len() {
			t.Errorf("%s 用例数不一致：参考 %d，Go %d", group, want.Len(), len(gotGroup))
		}
	}
}

// expectedKinds 是 expected.json 里"用例字典"型的分组（其余是常量与平台清单）。
func expectedKinds() []string {
	return []string{"ps_error", "shell_kind", "powershell_exe", "pick_shell", "shell_argv",
		"split", "operator", "operator_problem", "mangled", "merge", "plan", "script",
		"script_display", "encoding_hint", "script_names", "describe"}
}

// buildGo 复刻 regen.py 的 build()：同一批输入 → 同一套形状。
func buildGo(cases *pyjson.Object, tmp string, fixtures map[string]string) map[string]any {
	// constants：写进命令里的那几个字符串是契约，逐字对。
	posixSuffixes := make([]any, len(shellenv.PosixScriptSuffixes))
	for i, item := range shellenv.PosixScriptSuffixes {
		posixSuffixes[i] = item
	}
	windowsSuffixes := make([]any, len(shellenv.WindowsScriptSuffixes))
	for i, item := range shellenv.WindowsScriptSuffixes {
		windowsSuffixes[i] = item
	}
	interpreters := map[string]any{}
	for suffix, names := range shellenv.InterpreterSuffixes {
		list := make([]any, len(names))
		for i, name := range names {
			list[i] = name
		}
		interpreters[suffix] = list
	}

	out := map[string]any{
		"constants": map[string]any{
			"PS_EXIT_TAIL":            shellenv.PSExitTail,
			"PS_UTF8_PREFIX":          shellenv.PSUtf8Prefix,
			"POSIX_SCRIPT_SUFFIXES":   posixSuffixes,
			"WINDOWS_SCRIPT_SUFFIXES": windowsSuffixes,
			"INTERPRETER_SUFFIXES":    interpreters,
		},
		"ps_error":         map[string]any{},
		"shell_kind":       map[string]any{},
		"powershell_exe":   map[string]any{},
		"pick_shell":       map[string]any{},
		"shell_argv":       map[string]any{},
		"split":            map[string]any{},
		"operator":         map[string]any{},
		"operator_problem": map[string]any{},
		"mangled":          map[string]any{},
		"merge":            map[string]any{},
		"plan":             map[string]any{},
		"script":           map[string]any{},
		"script_display":   map[string]any{},
		"encoding_hint":    map[string]any{},
		"script_names":     map[string]any{},
		"describe":         map[string]any{},
	}

	for _, raw := range golden.Arr(cases, "ps_error_cases") {
		c := golden.Obj(raw)
		out["ps_error"].(map[string]any)[golden.Str(c, "id")] =
			shellenv.LooksLikePSError(caseText(c))
	}
	for _, raw := range golden.Arr(cases, "shell_kind_cases") {
		c := golden.Obj(raw)
		out["shell_kind"].(map[string]any)[golden.Str(c, "id")] =
			shellenv.ShellKind(golden.Str(c, "platform"), whichFor(cases, c))
	}
	for _, raw := range golden.Arr(cases, "powershell_exe_cases") {
		c := golden.Obj(raw)
		out["powershell_exe"].(map[string]any)[golden.Str(c, "id")] =
			shellenv.PowershellExe(whichFor(cases, c), golden.Str(c, "platform"))
	}
	for _, raw := range golden.Arr(cases, "pick_shell_cases") {
		c := golden.Obj(raw)
		out["pick_shell"].(map[string]any)[golden.Str(c, "id")] =
			shellenv.PickShell(golden.Str(c, "command"), golden.Str(c, "platform"), whichFor(cases, c))
	}
	for _, raw := range golden.Arr(cases, "shell_argv_cases") {
		c := golden.Obj(raw)
		argv := shellenv.ShellArgv(golden.Str(c, "command"), golden.Str(c, "platform"),
			shellStr(c, "shell"), whichFor(cases, c))
		out["shell_argv"].(map[string]any)[golden.Str(c, "id")] = stringsToAny(argv)
	}
	for _, raw := range golden.Arr(cases, "split_cases") {
		c := golden.Obj(raw)
		value, err := shellenv.SplitCommandLine(golden.Str(c, "text"), golden.Str(c, "platform"))
		out["split"].(map[string]any)[golden.Str(c, "id")] = callResult(value, err)
	}
	for _, raw := range golden.Arr(cases, "operator_cases") {
		c := golden.Obj(raw)
		out["operator"].(map[string]any)[golden.Str(c, "id")] =
			shellenv.FindShellOperator(golden.Str(c, "text"))
	}
	for _, raw := range golden.Arr(cases, "operator_problem_cases") {
		c := golden.Obj(raw)
		out["operator_problem"].(map[string]any)[golden.Str(c, "id")] =
			shellenv.OperatorProblem(golden.Str(c, "operator"))
	}
	for _, raw := range golden.Arr(cases, "mangled_cases") {
		c := golden.Obj(raw)
		out["mangled"].(map[string]any)[golden.Str(c, "id")] =
			shellenv.FirstMangledPath(golden.StrList(c, "argv"))
	}
	for _, raw := range golden.Arr(cases, "merge_cases") {
		c := golden.Obj(raw)
		merged := shellenv.MergeExistingPath(golden.StrList(c, "tokens"), existsFor(c))
		out["merge"].(map[string]any)[golden.Str(c, "id")] = callResult(merged, nil)
	}
	for _, raw := range golden.Arr(cases, "plan_cases") {
		c := golden.Obj(raw)
		plan, err := shellenv.PlanCommand(golden.StrList(c, "argv"), golden.Str(c, "platform"), existsFor(c))
		id := golden.Str(c, "id")
		if err != nil {
			out["plan"].(map[string]any)[id] = errorResult(err)
			continue
		}
		argv := make([]any, len(plan.Argv))
		for i, item := range plan.Argv {
			argv[i] = item
		}
		out["plan"].(map[string]any)[id] = map[string]any{
			"argv": argv, "note": plan.Note, "problem": plan.Problem, "ok": plan.OK(),
		}
	}
	for _, raw := range golden.Arr(cases, "script_cases") {
		c := golden.Obj(raw)
		plan := shellenv.ScriptArgv(filepath.Join(tmp, golden.Str(c, "file")),
			golden.Str(c, "platform"), whichFor(cases, c))
		id := golden.Str(c, "id")
		out["script"].(map[string]any)[id] = normalize(plan.ToDict(), tmp)
		out["script_display"].(map[string]any)[id] = normalize(plan.Display(), tmp)
	}
	for _, raw := range golden.Arr(cases, "encoding_hint_cases") {
		c := golden.Obj(raw)
		plan := shellenv.ScriptPlan{Path: filepath.Join(tmp, golden.Str(c, "file")),
			Tool: golden.Str(c, "tool")}
		out["encoding_hint"].(map[string]any)[golden.Str(c, "id")] =
			normalize(shellenv.ScriptEncodingHint(plan.Path, plan), tmp)
	}
	for _, raw := range golden.Arr(cases, "script_names_cases") {
		c := golden.Obj(raw)
		out["script_names"].(map[string]any)[golden.Str(c, "id")] =
			stringsToAny(shellenv.DefaultScriptNames(golden.Str(c, "platform")))
	}
	for _, raw := range golden.Arr(cases, "describe_cases") {
		c := golden.Obj(raw)
		out["describe"].(map[string]any)[golden.Str(c, "id")] =
			normalize(shellenv.Describe(whichFor(cases, c), golden.Str(c, "platform")), tmp)
	}
	return out
}

// caseText 复刻 regen 的 case_text（text 或 text_repeat）。
func caseText(c *pyjson.Object) string {
	if golden.Has(c, "text") {
		return golden.Str(c, "text")
	}
	repeat := golden.Obj(golden.Value(c, "text_repeat"))
	return strings.Repeat(golden.Str(repeat, "char"), int(golden.Int(repeat, "count"))) +
		strings.TrimSuffix(golden.Str(repeat, "suffix"), "")
}

// whichFor 造出这条用例的假 which（内联表或命名表）。
func whichFor(cases *pyjson.Object, c *pyjson.Object) shellenv.Which {
	table := map[string]string{}
	raw := golden.Value(c, "which")
	if obj := golden.Obj(raw); obj != nil {
		for _, field := range obj.Fields() {
			table[field.Key] = mustString(field.Value)
		}
	} else if name, ok := raw.(string); ok {
		tables := golden.Obj(golden.Value(cases, "which_tables"))
		for _, field := range golden.Obj(golden.Value(tables, name)).Fields() {
			table[field.Key] = mustString(field.Value)
		}
	}
	return func(name string) string { return table[name] }
}

// existsFor 复刻 regen 的 `exists=lambda p, allowed=set(case["existing"]): p in allowed`。
func existsFor(c *pyjson.Object) func(string) bool {
	allowed := map[string]bool{}
	for _, item := range golden.StrList(c, "existing") {
		allowed[item] = true
	}
	return func(path string) bool { return allowed[path] }
}

// callResult 复刻 regen 的 call()：列表 → {"result":"list",...}，报错 → {"result":"error",...}。
func callResult(value []string, err error) any {
	if err != nil {
		return errorResult(err)
	}
	return map[string]any{"result": "list", "value": stringsToAny(value)}
}

// errorResult 只保留**语义类型**：Python 的 ValueError ↔ Go 的两个 shlex 错误（文案不进契约）。
func errorResult(err error) any {
	name := "error"
	if err == shellenv.ErrNoClosingQuotation || err == shellenv.ErrNoEscapedCharacter {
		name = "ValueError"
	}
	return map[string]any{"result": "error", "error": name}
}

// normalize 把临时目录前缀与解释器路径换成 `<TMP>` / `<PYTHON>`（与 regen.py 一一对应）。
func normalize(value any, tmp string) any {
	switch x := value.(type) {
	case string:
		out := strings.ReplaceAll(x, tmp, "<TMP>")
		out = strings.ReplaceAll(out, filepath.ToSlash(tmp), "<TMP>")
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalize(item, tmp)
		}
		return out
	case []string:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalize(item, tmp)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, item := range x {
			out[key] = normalize(item, tmp)
		}
		return out
	default:
		return value
	}
}

func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText != wantText {
		t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
	}
}

func writeFixture(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写夹具失败 %s：%v", path, err)
	}
}

func mustString(value any) string {
	text, _ := value.(string)
	return text
}

func shellStr(obj *pyjson.Object, key string) string { return golden.Str(obj, key) }

func stringsToAny(items []string) []any {
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = item
	}
	return out
}
