package sandbox_test

import (
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
)

// `sandbox/{analyzer,policy,snapshot}.py` 金标重放（P2 第十九块）。
//
// 这一层冻的是**安全判据的全部**：T0–T3 真值表（**T3 永不自动放行**）、危险命令真值表、
// `sudo`/`su` 直接拒绝、会话级族记忆的适用范围、项目根外绝对路径的升档、
// 复合命令取最高级、以及快照/回滚的落点与顺序。
//
// **注入面**（与 regen 侧一一对应）：假 `Platform`（只影响 `shellenv` 切词）、假文件树
// （读**写**两面：`mkdir`/`exists`/`is_file`/`read`/`open("a")`/`copy2`/`unlink`）、
// 假 `Run`（两支 `git` 的 argv + 整数秒超时逐字进 `calls`）、假 `Now`。
// **一次真写盘、一次真子进程都没有** —— 生产的 `Run` 原语自己挂
// `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`，由 `assembly_test.go` 的哨兵单测单独钉。
func TestGoldenSandbox(t *testing.T) {
	cases, expected, err := golden.Load("sandbox")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("sandbox")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		result, calls := runSandboxCase(t, c)
		got := pyjson.NewObjectFrom(
			pyjson.F("result", result),
			pyjson.F("calls", callsToAny(calls)),
		)
		if diff, overridden := allowed[id]; overridden {
			if diff.GoResult == "error" && !sandboxIsError(got) {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错：%s", id, diff.Reason,
					pyjson.CanonicalString(got))
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, sandboxShorten(wantCanon, 900),
				sandboxShorten(gotCanon, 900))
		}
	}
	// ⚠ v0.56.104：105 → 108。加的三条是 T2 审批契约的正面判据
	// （`t2_confirm_once_first_asks` / `t2_confirm_always_asks` / `t2_default_without_cfg_asks`），
	// 另有两条旧用例在**同名形状**下换了 id 与期望
	// （`t2_always_user_even_with_auto` → `t2_auto_allows`、
	//  `approved_types_do_not_affect_t2` → `t2_confirm_once_approved_allows`）——
	// 原因写在 `deployfix/src/internal/sandbox/policy.go` 文件头：设置页的 `approval.tier2`
	// 以前是个假下拉框（改完保存、新会话照样每条系统级命令都弹卡）。
	if seen != 108 {
		t.Errorf("金标里共有 108 条用例，实际遍历到 %d 条", seen)
	}
}

// TestSandboxConstants 常量表也是契约：规则表（**保序**：在前者先命中）、危险模式表、
// 复合分隔符、Windows 开关、Windows 命令族、设备文件豁免、策略常量。
func TestSandboxConstants(t *testing.T) {
	_, expected, err := golden.Load("sandbox")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	want := golden.Obj(golden.Value(expected, "constants"))
	if want == nil {
		t.Fatal("金标里没有 constants")
	}
	got := sandbox.Constants()
	wantResult := want
	for _, field := range wantResult.Fields() {
		value, present := got[field.Key]
		if !present {
			t.Errorf("常量表缺了 %s（金标里有）", field.Key)
			continue
		}
		if pyjson.CanonicalString(value) != pyjson.CanonicalString(field.Value) {
			t.Errorf("常量 %s 与参考实现不一致\n  参考: %s\n  Go  : %s", field.Key,
				sandboxShorten(pyjson.CanonicalString(field.Value), 400),
				sandboxShorten(pyjson.CanonicalString(value), 400))
		}
	}
	if len(got) != len(wantResult.Fields()) {
		t.Errorf("常量表的键数不一致：got %d want %d", len(got), len(wantResult.Fields()))
	}
}

// TestT3IsNeverAutoApproved 把"**T3 永不自动放行**"钉成一条独立单测。
//
// 金标那一条（`t3_no_snapshot_denies` / `t3_with_snapshot_needs_explicit_confirm`）已经覆盖了
// 两个形状，这里再把**所有档位设置 × 有无快照**的笛卡尔积走一遍 —— 是"放宽一条就红"的正面判据：
// 任何 `auto` 都不该让 T3 变成自动放行。
func TestT3IsNeverAutoApproved(t *testing.T) {
	analysis := &sandbox.CommandAnalysis{Argv: []string{"rm", "-rf", "/"}, Tier: 3, Danger: true,
		Family: "rm -rf"}
	settings := []any{"auto", "confirm-once", "confirm-always", "danger", "", nil, 5}
	for _, setting := range settings {
		for _, hasSnapshot := range []bool{false, true} {
			decision := sandbox.DecideApproval(analysis, map[string]any{"tier3": setting},
				nil, hasSnapshot, nil)
			if decision.Action == sandbox.Auto {
				t.Errorf("T3 被自动放行了：setting=%v has_snapshot=%v → %+v",
					setting, hasSnapshot, decision)
			}
			if !hasSnapshot && decision.Action != "deny" {
				t.Errorf("T3 无快照时该 deny：setting=%v → %+v", setting, decision)
			}
			if hasSnapshot && decision.Action != "user" {
				t.Errorf("T3 有快照时该 user（显式确认）：setting=%v → %+v", setting, decision)
			}
		}
	}
	// 会话级族记忆**也不能**放过 T3（哪怕族名已经被批准过）。
	decision := sandbox.DecideApproval(analysis, map[string]any{"tier3": "auto"}, nil, true,
		[]string{"rm -rf"})
	if decision.Action == sandbox.Auto {
		t.Errorf("族记忆把 T3 放行了：%+v", decision)
	}
}

// TestHostPathStrFollowsPathlib 路径代数**本身就是契约**（docs §10.4 第 109 条）：
// `""` → `.`、`a//b/` → `a/b`、`a/../b` **原样保留**（`filepath.Clean` 会吃掉 `..`）。
func TestHostPathStrFollowsPathlib(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "."},
		{".", "."},
		{"a//b/", "a/b"},
		{"a/../b", "a/../b"},
		{"./x", "x"},
		{"/usr/bin/", "/usr/bin"},
		{"/", "/"},
	}
	for _, item := range cases {
		if got := sandbox.HostPathStr(item.in); got != item.want {
			t.Errorf("HostPathStr(%q) = %q，期望 %q", item.in, got, item.want)
		}
	}
	// `Path("/proj/src/app.py").parents` 含 `/proj`，而 `Path("/proj")` 的 parents 只有 `/`
	parents := sandbox.HostPathParents("/proj/src/app.py")
	if strings.Join(parents, ",") != "/proj/src,/proj,/" {
		t.Errorf("HostPathParents 不对：%v", parents)
	}
	if got := sandbox.HostPathParents("/proj"); strings.Join(got, ",") != "/" {
		t.Errorf("HostPathParents(\"/proj\") 不对：%v", got)
	}
}

// ── 逐条用例分发（与 regen 的 `dispatch` 一一对应）──────────────────────────

func runSandboxCase(t *testing.T, c *pyjson.Object) (any, []*pyjson.Object) {
	t.Helper()
	fake := newSandboxFake(c)
	result := dispatchSandbox(t, fake, c)
	return result, fake.calls
}

func dispatchSandbox(t *testing.T, fake *sandboxFake, c *pyjson.Object) any {
	t.Helper()
	switch fn := golden.Str(c, "fn"); fn {
	case "analyze":
		analysis, err := sandbox.AnalyzeCommand(fake.analyzerDeps(), sandboxCommand(c), projectRootOf(c))
		if err != nil {
			t.Fatalf("%s 不该报错：%v", golden.Str(c, "id"), err)
		}
		return analysisDict(analysis)
	case "analysis_error":
		_, err := sandbox.AnalyzeCommand(fake.analyzerDeps(), sandboxCommand(c), projectRootOf(c))
		if err == nil {
			return pyjson.NewObjectFrom(pyjson.F("error", nil))
		}
		return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>: "+err.Error()))
	case "decide":
		analysis := analysisFromCase(t, c)
		if analysis == nil {
			built, err := sandbox.AnalyzeCommand(fake.analyzerDeps(), sandboxCommand(c),
				projectRootOf(c))
			if err != nil {
				t.Fatalf("decide 用例的命令解析失败：%v", err)
			}
			analysis = built
		}
		decision := sandbox.DecideApproval(analysis, sandboxApprovalCfg(c),
			golden.StrList(c, "approved_types"), golden.Bool(c, "has_snapshot"),
			golden.StrList(c, "approved_families"))
		return pyjson.NewObjectFrom(pyjson.F("action", decision.Action),
			pyjson.F("reason", decision.Reason))
	case "family_of":
		return sandbox.FamilyOf(golden.StrList(c, "argv"))
	case "split_segments":
		return anyStrings(sandbox.SplitSegments(golden.Str(c, "command")))
	case "classify":
		tier, reason, err := sandbox.Classify(golden.StrList(c, "argv"))
		if err != nil {
			t.Fatalf("classify 不该报错：%v", err)
		}
		return []any{tier, reason}
	case "display":
		analysis := &sandbox.CommandAnalysis{Argv: golden.StrList(c, "argv")}
		return analysis.Display()
	case "snapshot_scenario":
		return snapshotScenario(t, fake, c)
	}
	t.Fatalf("未知 fn：%s", golden.Str(c, "fn"))
	return nil
}

// sandboxCommand 复刻 regen 的"命令可以是 list 也可以是 str"。
func sandboxCommand(c *pyjson.Object) any {
	value := golden.Value(c, "command")
	switch item := value.(type) {
	case []any:
		out := make([]string, 0, len(item))
		for _, entry := range item {
			if text, ok := entry.(string); ok {
				out = append(out, text)
			}
		}
		return out
	case string:
		return item
	}
	return []string{}
}

func projectRootOf(c *pyjson.Object) *string {
	if !golden.Has(c, "project_root") {
		return nil
	}
	value := golden.Value(c, "project_root")
	if value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return nil
	}
	return &text
}

func analysisDict(analysis *sandbox.CommandAnalysis) *pyjson.Object {
	segments := []any{}
	for _, segment := range analysis.Segments {
		segments = append(segments, anyStrings(segment))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("argv", anyStrings(analysis.Argv)),
		pyjson.F("segments", segments),
		pyjson.F("tier", analysis.Tier),
		pyjson.F("danger", analysis.Danger),
		pyjson.F("reason", analysis.Reason),
		pyjson.F("family", analysis.Family),
		pyjson.F("display", analysis.Display()),
	)
}

// analysisFromCase 复刻 regen 的 `_analysis`（用例直接给一份分析结果时）。
func analysisFromCase(t *testing.T, c *pyjson.Object) *sandbox.CommandAnalysis {
	t.Helper()
	spec := golden.Obj(golden.Value(c, "analysis"))
	if spec == nil {
		return nil
	}
	segments := [][]string{}
	for _, raw := range golden.Arr(spec, "segments") {
		inner := []string{}
		if items, ok := raw.([]any); ok {
			for _, entry := range items {
				if text, ok := entry.(string); ok {
					inner = append(inner, text)
				}
			}
		}
		segments = append(segments, inner)
	}
	return &sandbox.CommandAnalysis{
		Argv:     golden.StrList(spec, "argv"),
		Segments: segments,
		Tier:     int(golden.Int(spec, "tier")),
		Danger:   golden.Bool(spec, "danger"),
		Reason:   golden.Str(spec, "reason"),
		Family:   golden.Str(spec, "family"),
	}
}

func sandboxApprovalCfg(c *pyjson.Object) map[string]any {
	table := golden.Obj(golden.Value(c, "approval_cfg"))
	if table == nil {
		return nil
	}
	out := map[string]any{}
	for _, field := range table.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

// snapshotScenario 复刻 regen 的 `_snapshot_scenario`：一串操作 → 每步的结果。
func snapshotScenario(t *testing.T, fake *sandboxFake, c *pyjson.Object) any {
	t.Helper()
	manager, err := sandbox.NewSnapshotManager(fake.snapshotDeps(), golden.Str(c, "session_dir"),
		golden.Str(c, "project_root"))
	if err != nil {
		t.Fatalf("建 SnapshotManager 失败：%v", err)
	}
	out := []any{}
	for _, raw := range golden.Arr(c, "steps") {
		step := golden.Obj(raw)
		switch op := golden.Str(step, "op"); op {
		case "backup":
			entry, err := manager.BackupFile(golden.Str(step, "path"))
			if err != nil {
				t.Fatalf("backup 失败：%v", err)
			}
			out = append(out, entry.ToDict())
		case "exec_pre":
			out = append(out, manager.RecordExecPre(golden.StrList(step, "argv")).ToDict())
		case "entries":
			entries, err := manager.Entries()
			if err != nil {
				t.Fatalf("entries 失败：%v", err)
			}
			rows := []any{}
			for _, entry := range entries {
				rows = append(rows, entry.ToDict())
			}
			out = append(out, rows)
		case "rollback":
			restored, err := manager.RollbackFiles()
			if err != nil {
				t.Fatalf("rollback 失败：%v", err)
			}
			out = append(out, anyStrings(restored))
		case "appends":
			out = append(out, fake.appendsObject())
		default:
			t.Fatalf("未知 step：%s", op)
		}
	}
	return out
}

// ── 假件 ────────────────────────────────────────────────────────────────────

type sandboxRunSpec struct {
	code   int
	stdout string
}

type sandboxFake struct {
	files    map[string]string
	dirs     map[string]bool
	appends  []appendRecord
	platform string
	runs     map[string]sandboxRunSpec
	raises   map[string]string
	now      string
	calls    []*pyjson.Object
}

type appendRecord struct {
	path string
	text string
}

func newSandboxFake(c *pyjson.Object) *sandboxFake {
	fake := &sandboxFake{
		files: map[string]string{}, dirs: map[string]bool{}, runs: map[string]sandboxRunSpec{},
		raises: map[string]string{}, platform: golden.Str(c, "platform"),
		now: golden.Str(c, "now"),
	}
	if fake.platform == "" {
		fake.platform = "linux"
	}
	if fake.now == "" {
		fake.now = "2026-01-02T03:04:05.123456+00:00"
	}
	spec := golden.Obj(golden.Value(c, "fs"))
	if spec != nil {
		for _, item := range golden.Arr(spec, "dirs") {
			if text, ok := item.(string); ok {
				fake.dirs[text] = true
			}
		}
		if files := golden.Obj(golden.Value(spec, "files")); files != nil {
			for _, field := range files.Fields() {
				text, _ := field.Value.(string)
				fake.files[field.Key] = text
			}
		}
	}
	if table := golden.Obj(golden.Value(c, "run")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			fake.runs[field.Key] = sandboxRunSpec{code: int(golden.Int(row, "rc")),
				stdout: golden.Str(row, "stdout")}
		}
	}
	if table := golden.Obj(golden.Value(c, "run_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.raises[field.Key] = text
		}
	}
	return fake
}

func (f *sandboxFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *sandboxFake) analyzerDeps() sandbox.AnalyzerDeps {
	return sandbox.AnalyzerDeps{Platform: func() string { return f.platform }}
}

func (f *sandboxFake) snapshotDeps() sandbox.SnapshotDeps {
	return sandbox.SnapshotDeps{FS: f, Run: f.runFn, Now: func() string { return f.now }}
}

func (f *sandboxFake) runFn(argv []string, timeoutSeconds int) (*sandbox.RunResult, error) {
	key := strings.Join(argv, " ")
	f.record(pyjson.F("run", anyStrings(argv)), pyjson.F("timeout", timeoutSeconds))
	switch f.raises[key] {
	case "timeout":
		return nil, fmt.Errorf("context deadline exceeded（假件：%s）", key)
	case "oserror":
		return nil, fmt.Errorf("runner 起不来（假件：%s）", key)
	}
	spec, present := f.runs[key]
	if !present {
		// regen 的假件是 `RUN.get(key) or {"rc": 1}` —— **没声明的命令回 rc 1**
		// （"git 说不上来"那条既有分支；回 rc 0 会让 `git_head` 变成空串而不是 None）。
		spec = sandboxRunSpec{code: 1}
	}
	return &sandbox.RunResult{Code: spec.code, Stdout: spec.stdout}, nil
}

// ── SnapshotFS 的假实现 ─────────────────────────────────────────────────────

func (f *sandboxFake) Mkdir(path string, parents bool, existOK bool) error {
	f.record(pyjson.F("mkdir", path), pyjson.F("parents", parents), pyjson.F("exist_ok", existOK))
	f.dirs[sandbox.HostPathStr(path)] = true
	if parents {
		for _, parent := range sandbox.HostPathParents(path) {
			f.dirs[parent] = true
		}
	}
	return nil
}

func (f *sandboxFake) Exists(path string) bool {
	f.record(pyjson.F("exists", path))
	normalized := sandbox.HostPathStr(path)
	return f.dirs[normalized] || containsKey(f.files, normalized)
}

func (f *sandboxFake) IsFile(path string) bool {
	f.record(pyjson.F("is_file", path))
	return containsKey(f.files, sandbox.HostPathStr(path))
}

func (f *sandboxFake) ReadText(path string) (string, error) {
	f.record(pyjson.F("read", path))
	normalized := sandbox.HostPathStr(path)
	if !containsKey(f.files, normalized) {
		return "", fmt.Errorf("No such file or directory: %s", path)
	}
	return f.files[normalized], nil
}

func (f *sandboxFake) AppendText(path string, text string) error {
	f.record(pyjson.F("open", path), pyjson.F("mode", "a"))
	normalized := sandbox.HostPathStr(path)
	f.appends = append(f.appends, appendRecord{path: normalized, text: text})
	f.files[normalized] = f.files[normalized] + text
	return nil
}

func (f *sandboxFake) Copy2(src string, dst string) error {
	f.record(pyjson.F("copy2", []any{src, dst}))
	normalizedSrc, normalizedDst := sandbox.HostPathStr(src), sandbox.HostPathStr(dst)
	if !containsKey(f.files, normalizedSrc) {
		return fmt.Errorf("No such file or directory: %s", src)
	}
	f.files[normalizedDst] = f.files[normalizedSrc]
	return nil
}

func (f *sandboxFake) Unlink(path string) error {
	f.record(pyjson.F("unlink", path))
	delete(f.files, sandbox.HostPathStr(path))
	return nil
}

// appendsObject 复刻 regen 的 `dict(TREE.appends)`（**按首次出现的顺序**）。
func (f *sandboxFake) appendsObject() *pyjson.Object {
	fields := []pyjson.Field{}
	seen := map[string]bool{}
	for _, item := range f.appends {
		if seen[item.path] {
			continue
		}
		seen[item.path] = true
		fields = append(fields, pyjson.F(item.path, f.files[item.path]))
	}
	return pyjson.NewObjectFrom(fields...)
}

func containsKey(table map[string]string, key string) bool {
	_, present := table[key]
	return present
}

func anyStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func callsToAny(items []*pyjson.Object) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func sandboxIsError(value any) bool {
	object := golden.Obj(value)
	if object == nil {
		return false
	}
	inner := golden.Obj(golden.Value(object, "result"))
	if inner == nil {
		return false
	}
	_, ok := inner.Get("error")
	return ok
}

func sandboxShorten(text string, limit int) string {
	if len([]rune(text)) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}
