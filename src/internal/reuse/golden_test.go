package reuse_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/reuse"
)

// 项目复用判定面（`intake/reuse.py`，721 行）金标重放（P2 第十八块）。
//
// 这一层冻的是"上次的成果还在不在"的**全部可观察语义**：git 事实（含"未跟踪不算脏"）、
// 构建产物与源码的新旧、依赖目录与锁文件、环境补丁（脚本 + 会话命令 + 登记表三处抽取与合并）、
// 登记行容忍、扫描预算（12 个一级目录 / 4000？不 —— 6000 文件 / 40 个脚本 / 64KB）、
// 以及**用户可见的会话上下文块**（`Render` 逐字）。
//
// **注入面**（与 regen 侧一一对应）：假只读文件系统（expanduser / is_dir / is_file / iterdir /
// glob / scandir / stat / read_text）、假 `Runner`（git：argv + cwd + 超时逐字进 `calls`）。
// **一次真读盘、一次真子进程都没有** —— 生产的 `Runner` 原语自己挂
// `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 闸门，那一条由 `assembly_test.go` 的哨兵单测单独钉。
func TestGoldenReuse(t *testing.T) {
	cases, expected, err := golden.Load("reuse")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("reuse")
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
		got := runReuseCase(t, c)
		if diff, overridden := allowed[id]; overridden {
			if diff.GoResult == "error" && !isErrorResult(got) {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错：%s", id,
					shorten(diff.Reason, 40), pyjson.CanonicalString(got))
			}
			continue
		}
		if gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want); gotCanon != wantCanon {
			t.Errorf("%s 不一致\n%s", id, firstDifference(wantCanon, gotCanon))
		}
	}
	if seen != 62 {
		t.Errorf("金标里共有 62 条用例，实际遍历到 %d 条", seen)
	}
}

// firstDifference 给"第一处差异"的窗口文本（整份 900 字截断会把差异埋在中间）。
func firstDifference(want string, got string) string {
	index := 0
	for index < len(want) && index < len(got) && want[index] == got[index] {
		index++
	}
	start := index - 120
	if start < 0 {
		start = 0
	}
	window := func(text string) string {
		end := index + 220
		if end > len(text) {
			end = len(text)
		}
		if start > len(text) {
			return ""
		}
		return text[start:end]
	}
	return fmt.Sprintf("  第一处差异在第 %d 字节\n  参考: …%s…\n  Go  : …%s…\n"+
		"  （want %d 字节 / got %d 字节）", index, window(want), window(got), len(want), len(got))
}

// TestReuseConstants 常量表也是契约：跳过目录 / 源码扩展名 / 构建清单 / jar 过滤 /
// 环境键白名单 / 脚本范围 / 扫描预算。
func TestReuseConstants(t *testing.T) {
	_, expected, err := golden.Load("reuse")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	want := golden.Obj(golden.Value(expected, "constants"))
	if want == nil {
		t.Fatal("金标里没有 constants")
	}
	got := reuse.Constants()
	for _, field := range want.Fields() {
		value, _ := got.Get(field.Key)
		if pyjson.CanonicalString(value) != pyjson.CanonicalString(field.Value) {
			t.Errorf("常量 %s 与参考实现不一致\n  参考: %s\n  Go  : %s", field.Key,
				pyjson.CanonicalString(field.Value), pyjson.CanonicalString(value))
		}
	}
	if len(got.Fields()) != len(want.Fields()) {
		t.Errorf("常量表的键数不一致：got %d want %d", len(got.Fields()), len(want.Fields()))
	}
}

// TestRenderKeepsLineOrder 顺序类契约：会话上下文块是**用户可见文案**，
// 行的顺序与逐字内容都进契约（`CanonicalString` 看不见顺序，这里单独钉一行序列）。
func TestRenderKeepsLineOrder(t *testing.T) {
	report := pyjson.NewObjectFrom(
		pyjson.F("root", "/proj"), pyjson.F("exists", true), pyjson.F("reuse", true),
		pyjson.F("summary", "增量部署：可跳过 git clone"),
		pyjson.F("git", pyjson.NewObjectFrom(pyjson.F("present", true), pyjson.F("clean", true),
			pyjson.F("head", "cafe123"))),
		pyjson.F("known", pyjson.NewObjectFrom(pyjson.F("registered", false))),
		pyjson.F("env_patches", []any{}),
		pyjson.F("advice", []any{"先看事实"}),
	)
	text := reuse.Render(report)
	lines := strings.Split(text, "\n")
	if len(lines) != 6 {
		t.Fatalf("应当 6 行（末尾两条纪律），实际 %d：\n%s", len(lines), text)
	}
	if !strings.HasPrefix(lines[0], "# 这个项目上次部署过") {
		t.Errorf("第一行应当是标题，实际 %q", lines[0])
	}
	if lines[1] != "- 工程目录：/proj（已存在；git 干净 @ cafe123）" {
		t.Errorf("第二行不对：%q", lines[1])
	}
	if lines[2] != "- 结论：增量部署：可跳过 git clone" {
		t.Errorf("第三行不对：%q", lines[2])
	}
	if lines[3] != "- 先看事实" {
		t.Errorf("第四行不对：%q", lines[3])
	}
	if !strings.HasPrefix(lines[4], "- 纪律：") {
		t.Errorf("第五行应当是纪律，实际 %q", lines[4])
	}
	if !strings.HasPrefix(lines[5], "- 环境补丁要作用于") {
		t.Errorf("最后一行应当是环境补丁那条纪律，实际 %q", lines[5])
	}
}

// ── 逐条用例分发（与 regen 的 `dispatch` 一一对应）──────────────────────────

func runReuseCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fake := newReuseFake(c)
	deps := reuse.Deps{FS: fake, Runner: fake.run, GateEnv: func(string) string { return "" }}
	result := dispatchReuse(t, deps, fake, c)
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", anyObjects(fake.calls)),
	)
}

func dispatchReuse(t *testing.T, deps reuse.Deps, fake *reuseFake, c *pyjson.Object) any {
	t.Helper()
	root := golden.Str(c, "root")
	if root == "" {
		root = "/proj"
	}
	switch fn := golden.Str(c, "fn"); fn {
	case "normalize_repo_url":
		return reuse.NormalizeRepoURL(strOrNil(golden.Value(c, "url")))
	case "is_repo_url":
		return reuse.IsRepoURL(strOrNil(golden.Value(c, "text")))
	case "is_env_key":
		return reuse.IsEnvKey(golden.Str(c, "key"))
	case "extract_env":
		out := []any{}
		for _, pair := range reuse.ExtractEnv(golden.Str(c, "text")) {
			out = append(out, []any{pair[0], pair[1]})
		}
		return out
	case "iso":
		return reuse.Iso(numberOf(golden.Value(c, "stamp")))
	case "git_facts":
		return deps.GitFacts(root)
	case "remote_of":
		return deps.RemoteOf(root)
	case "same_origin":
		return deps.SameOrigin(root, strOrNil(golden.Value(c, "url")))
	case "walk_newest_source":
		newest, count, path := deps.WalkNewestSource(root)
		return []any{newest, count, path}
	case "first_level_bases":
		return anyStrings(deps.FirstLevelBases(root))
	case "jars":
		out := []any{}
		for _, item := range deps.Jars(root) {
			out = append(out, []any{item.MTime, item.Path})
		}
		return out
	case "web_dist":
		stamp, where := deps.WebDist(root)
		return []any{stamp, where}
	case "script_files":
		return anyStrings(deps.ScriptFiles(root))
	case "build_facts":
		return deps.BuildFacts(root)
	case "dep_facts":
		return deps.DepFacts(root)
	case "env_patches_from_scripts":
		return anyObjects(deps.EnvPatchesFromScripts(root))
	case "env_patches_from_commands":
		label := golden.Str(c, "label")
		if label == "" {
			label = "会话命令"
		}
		return anyObjects(reuse.EnvPatchesFromCommands(golden.Arr(c, "commands"), label))
	case "norm_patches":
		return anyObjects(reuse.NormPatches(golden.Arr(c, "patches")))
	case "merge_env_patches":
		return anyObjects(reuse.MergeEnvPatches(golden.Arr(c, "group_a"),
			golden.Arr(c, "group_b"), golden.Arr(c, "group_c")))
	case "row_facts":
		return reuse.RowFacts(rowFromCase(c))
	case "inspect":
		return reportResult(deps.Inspect(rootPtr(c, "/proj"), reuse.InspectOptions{
			Row: rowFromCase(c), Source: golden.Str(c, "source"), Git: gitFromCase(c)}))
	case "inspect_for_location":
		return reportResult(deps.InspectForLocation(strOrNil(golden.Value(c, "location")),
			strOrNil(golden.Value(c, "deploy_dir")), rowFromCase(c)))
	case "summary_line":
		return reuse.SummaryLine(caseReport(t, deps, fake, c))
	case "worth_reporting":
		return reuse.WorthReporting(caseReport(t, deps, fake, c))
	case "render":
		return reuse.Render(caseReport(t, deps, fake, c))
	}
	t.Fatalf("未知 fn：%s", golden.Str(c, "fn"))
	return nil
}

// caseReport 复刻 regen 的 `_case_report`：用例给了 `report` 就用它，否则现场跑一次 `inspect`。
func caseReport(t *testing.T, deps reuse.Deps, fake *reuseFake, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	if golden.Has(c, "report") {
		return golden.Obj(golden.Value(c, "report"))
	}
	return deps.Inspect(rootPtr(c, "/proj"), reuse.InspectOptions{
		Row: rowFromCase(c), Source: golden.Str(c, "source"), Git: gitFromCase(c)})
}

// reportResult 与 regen 的 `_report_result` 同形：`{report, keys}`（`keys` 钉住键序）。
func reportResult(report *pyjson.Object) *pyjson.Object {
	keys := []any{}
	for _, field := range report.Fields() {
		keys = append(keys, field.Key)
	}
	return pyjson.NewObjectFrom(pyjson.F("report", report), pyjson.F("keys", keys))
}

// rootPtr 取用例里的 root（`""` 与缺省都给默认值）。
func rootPtr(c *pyjson.Object, fallback string) *string {
	text := golden.Str(c, "root")
	if text == "" {
		text = fallback
	}
	return &text
}

// pyInt 复刻 `int(value or 0)`（登记表里的端口可能是字符串 —— 手改过的文件；
// 金标解出来的数字是 `json.Number`，不能落到默认分支）。
func pyInt(value any) int {
	switch item := value.(type) {
	case nil:
		return 0
	case bool:
		if item {
			return 1
		}
		return 0
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number)
		}
		if number, err := item.Float64(); err == nil {
			return int(number)
		}
		return 0
	case string:
		var out int
		if _, err := fmt.Sscanf(strings.TrimSpace(item), "%d", &out); err == nil {
			return out
		}
		return 0
	}
	return 0
}

// rowFromCase 把用例声明的登记行还原成 `reuse.Row`（参考侧是 `Deployed(**spec)`）。
func rowFromCase(c *pyjson.Object) *reuse.Row {
	raw := golden.Value(c, "row")
	if raw == nil {
		return nil
	}
	object := golden.Obj(raw)
	if object == nil {
		return nil
	}
	row := &reuse.Row{Name: golden.Str(object, "name"), SessionID: golden.Str(object, "session_id"),
		Port: pyInt(golden.Value(object, "port"))}
	for _, item := range golden.Arr(object, "ports") {
		row.Ports = append(row.Ports, pyInt(item))
	}
	if cmd := golden.Arr(object, "start_cmd"); cmd != nil {
		for _, item := range cmd {
			row.StartCmd = append(row.StartCmd, pyStr(item))
		}
	}
	if cmds := golden.Arr(object, "start_cmds"); cmds != nil {
		for _, item := range cmds {
			argv := []string{}
			if items, ok := item.([]any); ok {
				for _, entry := range items {
					argv = append(argv, pyStr(entry))
				}
			}
			row.StartCmds = append(row.StartCmds, argv)
		}
	}
	row.EnvPatches = golden.Arr(object, "env_patches")
	return row
}

// gitFromCase 取用例注入的 git 事实（`inspect(git=…)`）。
func gitFromCase(c *pyjson.Object) *pyjson.Object {
	if !golden.Has(c, "git") {
		return nil
	}
	return golden.Obj(golden.Value(c, "git"))
}

// ── 假只读文件系统 + 假 Runner（与 regen 的假件一一对应）─────────────────────

type fakeEntry struct {
	name   string
	path   string
	isDir  bool
	isFile bool
}

type reuseFake struct {
	kind   map[string]string
	order  []string
	meta   map[string]*pyjson.Object
	home   string
	runner map[string]*pyjson.Object
	raises map[string]string
	calls  []*pyjson.Object
}

func newReuseFake(c *pyjson.Object) *reuseFake {
	fake := &reuseFake{kind: map[string]string{}, meta: map[string]*pyjson.Object{},
		runner: map[string]*pyjson.Object{}, raises: map[string]string{}, home: "/home/tester"}
	if home := golden.Str(c, "home"); home != "" {
		fake.home = home
	}
	spec := golden.Obj(golden.Value(c, "fs"))
	if spec != nil {
		for _, item := range golden.StrList(spec, "dirs") {
			fake.put(item, "dir", nil)
		}
		if files := golden.Obj(golden.Value(spec, "files")); files != nil {
			for _, field := range files.Fields() {
				fake.put(field.Key, "file", golden.Obj(field.Value))
			}
		}
	}
	if table := golden.Obj(golden.Value(c, "runner")); table != nil {
		for _, field := range table.Fields() {
			fake.runner[field.Key] = golden.Obj(field.Value)
		}
	}
	if table := golden.Obj(golden.Value(c, "runner_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.raises[field.Key] = text
		}
	}
	return fake
}

func (f *reuseFake) put(item string, kind string, meta *pyjson.Object) {
	item = strings.TrimRight(item, "/")
	if item == "" {
		item = "/"
	}
	if _, ok := f.kind[item]; !ok {
		f.order = append(f.order, item)
	}
	f.kind[item] = kind
	if meta != nil {
		f.meta[item] = meta
	}
}

func (f *reuseFake) children(base string) []string {
	prefix := strings.TrimRight(base, "/") + "/"
	out := []string{}
	for _, item := range f.order {
		rest := strings.TrimPrefix(item, prefix)
		if !strings.HasPrefix(item, prefix) || strings.Contains(rest, "/") {
			continue
		}
		out = append(out, item)
	}
	return out
}

func (f *reuseFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *reuseFake) ExpandUser(path string) string {
	f.record(pyjson.F("expanduser", path))
	if path == "~" {
		return f.home
	}
	if strings.HasPrefix(path, "~/") {
		return f.home + path[1:]
	}
	return path
}

func (f *reuseFake) IsDir(path string) bool {
	f.record(pyjson.F("is_dir", path))
	return f.kind[path] == "dir"
}

func (f *reuseFake) IsFile(path string) bool {
	f.record(pyjson.F("file", path))
	return f.kind[path] == "file"
}

func (f *reuseFake) ListDir(path string) ([]string, error) {
	f.record(pyjson.F("iterdir", path))
	return f.children(path), nil
}

// Glob 复刻 `Path.glob`：**支持多段模式**（`target/*.jar`），最后一段用 filepath.Match。
func (f *reuseFake) Glob(base string, pattern string) []string {
	f.record(pyjson.F("glob", []any{base, pattern}))
	parts := strings.Split(pattern, "/")
	dir := strings.TrimRight(base, "/")
	for _, item := range parts[:len(parts)-1] {
		dir = dir + "/" + item
	}
	name := parts[len(parts)-1]
	out := []string{}
	for _, item := range f.children(dir) {
		if matched, err := filepath.Match(name, pathBase(item)); err == nil && matched {
			out = append(out, item)
		}
	}
	return out
}

func (f *reuseFake) ScanDir(path string) ([]reuse.DirEntry, error) {
	f.record(pyjson.F("scandir", path))
	out := []reuse.DirEntry{}
	for _, item := range f.children(path) {
		out = append(out, reuse.DirEntry{Name: pathBase(item), Path: item,
			IsDir: f.kind[item] == "dir", IsFile: f.kind[item] == "file"})
	}
	return out, nil
}

func (f *reuseFake) ReadText(path string) (string, error) {
	f.record(pyjson.F("read", path))
	meta := f.meta[path]
	if meta == nil {
		return "", fmt.Errorf("No such file or directory: %s", path)
	}
	if readFail, _ := meta.Get("read_fail"); readFail == true {
		return "", fmt.Errorf("Input/output error: %s", path)
	}
	value, ok := meta.Get("text")
	if !ok {
		return "", fmt.Errorf("No such file or directory: %s", path)
	}
	text, _ := value.(string)
	return text, nil
}

func (f *reuseFake) Stat(path string) (reuse.Stat, error) {
	f.record(pyjson.F("stat", path))
	if _, ok := f.kind[path]; !ok {
		return reuse.Stat{}, fmt.Errorf("No such file or directory: %s", path)
	}
	meta := f.meta[path]
	if meta == nil {
		return reuse.Stat{}, nil
	}
	return reuse.Stat{MTime: numberOf(golden.Value(meta, "mtime")),
		Size: int64(numberOf(golden.Value(meta, "size")))}, nil
}

// run 复刻假 `subprocess.run`：argv + 超时逐字进 calls（`_run` 在本模块里从不传 cwd），
// 异常分支回 error（`runGit` 会把它折成 `(-1, "")`，与参考实现 `_run` 的 `except` 一致）。
func (f *reuseFake) run(argv []string, cwd string, timeout time.Duration) (int, string, error) {
	key := strings.Join(argv, " ")
	f.record(pyjson.F("run", anyStrings(argv)), pyjson.F("timeout", timeout.Seconds()))
	switch f.raises[key] {
	case "timeout":
		return -1, "", fmt.Errorf("subprocess.TimeoutExpired: %s", key)
	case "oserror":
		return -1, "", fmt.Errorf("runner 起不来（假件：%s）", key)
	}
	spec := f.runner[key]
	if spec == nil {
		return 1, "", nil
	}
	return int(golden.Int(spec, "returncode")), golden.Str(spec, "stdout"), nil
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func pathBase(item string) string {
	if index := strings.LastIndex(item, "/"); index >= 0 {
		return item[index+1:]
	}
	return item
}

func numberOf(value any) float64 {
	switch item := value.(type) {
	case float64:
		return item
	case int:
		return float64(item)
	case int64:
		return float64(item)
	}
	if text := pyStr(value); text != "" {
		var out float64
		if _, err := fmt.Sscanf(text, "%g", &out); err == nil {
			return out
		}
	}
	return 0
}

func pyStr(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if value == nil {
		return ""
	}
	return fmt.Sprintf("%v", value)
}

func strOrNil(value any) *string {
	if value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		pointer := fmt.Sprintf("%v", value)
		return &pointer
	}
	return &text
}

func anyStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func anyObjects(items []*pyjson.Object) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func isErrorResult(value any) bool {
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

func shorten(text string, limit int) string {
	if len([]rune(text)) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}
