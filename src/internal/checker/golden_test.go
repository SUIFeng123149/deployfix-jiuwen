package checker_test

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/checker"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/verify"
)

// `checker` 金标重放（P4 第九块 · C 轨）。
//
// 冻的是【检查清单的**类型与顺序** + `yaml.safe_dump` 的逐字节正文 + 每一条探针的
// 用户可见文案 + 聚合结论 `ok_all` 的取法 + `calls`（argv/cwd/整数秒超时/路径/YAML 文本）】。
//
// **注入面与 regen.py 一一对应**：假 `subprocess`（`run` 记 argv+cwd+timeout）、假 `_http_ok`、
// 假 `yaml`（`safe_dump` 走**真 PyYAML 移植** `deps.DumpYAML`）、假 `resolve_compose`/`with_file`、
// 假 `find_compose`、六个假 verify helper、假文件系统。
// `GateEnv` 一律"全开"—— 金标重放走的是**注入的假件**，生产闸门由 `assembly_test.go`
// 的哨兵单测单独钉（别在金标里验闸门）。
func TestGoldenChecker(t *testing.T) {
	const wantCases = 46

	cases, expected, err := golden.Load("checker")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceCheckerHome(cases)
	// 允许差异清单必须**逐条写理由**（能改 Go 就别登记差异）
	allowed, err := golden.LoadAllowed("checker")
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
		got := runCheckerCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenChecker(wantCanon, 1600), shortenChecker(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenChecker(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧：`<LIVE_HOME>` → 固定 home、`<REAL_HOME>` → **跑 regen 那台机器**的真 home，
// 掩码之后两者都变成 `<HOME>`。Go 侧把两个占位符都换成 `<HOME>`（**键与值都要换** ——
// 假文件系统的键就是路径本身），于是两侧比的是**掩码之后**的文本。
func replaceCheckerHome(cases *pyjson.Object) *pyjson.Object {
	return replaceCheckerObject(cases, 0)
}

func replaceCheckerText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceCheckerObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceCheckerText(field.Key), replaceCheckerAny(field.Value, depth+1))
	}
	return out
}

func replaceCheckerAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceCheckerText(typed)
	case *pyjson.Object:
		return replaceCheckerObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceCheckerAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 假件（照抄 regen.py 的注入面：字段名与顺序以 regen 侧为准）────────────────
type checkerFake struct {
	files       map[string]string
	dirs        map[string]bool
	calls       []any
	runs        []*pyjson.Object
	runAt       int
	http        map[string]int
	ports       map[string]bool
	pods        []*pyjson.Object
	matched     []*pyjson.Object
	helmOK      bool
	helmLines   []string
	healthy     bool
	bad         []string
	systemd     bool
	composeFile *string
	resolve     []string
	yamlError   string
	yamlData    any
}

func (f *checkerFake) record(key string, value any) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(key, value)))
}

func (f *checkerFake) callsOrEmpty() []any {
	if f.calls == nil {
		return []any{}
	}
	return f.calls
}

// ── 假文件系统（照抄 FakePath 的记账口径）────────────────────────────────────
func (f *checkerFake) Exists(path string) bool {
	f.record("exists", path)
	if _, ok := f.files[path]; ok {
		return true
	}
	return f.dirs[path]
}

func (f *checkerFake) ReadText(path string) (string, error) {
	f.record("read_text", path)
	text, ok := f.files[path]
	if !ok {
		return "", errors.New("[Errno 2] No such file or directory")
	}
	return text, nil
}

func (f *checkerFake) WriteText(path string, text string) error {
	f.record("write_text", []any{path, text})
	f.files[path] = text
	return nil
}

func (f *checkerFake) Mkdir(path string, parents bool, existOK bool) error {
	f.record("mkdir", []any{path, parents, existOK})
	f.dirs[path] = true
	return nil
}

// ── 其余假原语 ──────────────────────────────────────────────────────────────
func (f *checkerFake) run(argv []string, cwd string, timeoutSeconds int) (*verify.RunResult, error) {
	argvAny := make([]any, 0, len(argv))
	for _, item := range argv {
		argvAny = append(argvAny, item)
	}
	var cwdAny any
	if cwd != "" {
		cwdAny = cwd
	}
	f.record("run", []any{argvAny, cwdAny, timeoutSeconds})
	row := pyjson.NewObject()
	if f.runAt < len(f.runs) {
		row = f.runs[f.runAt]
	}
	f.runAt++
	switch golden.Str(row, "raise") {
	case "FileNotFoundError":
		path := ""
		if len(argv) > 0 {
			path = argv[0]
		}
		return nil, verify.ExecutableNotFoundError{Path: path}
	case "TimeoutExpired":
		return nil, verify.ErrRunTimeout
	case "OSError":
		return nil, errors.New("boom")
	}
	return &verify.RunResult{
		Code:   int(golden.Int(row, "rc")),
		Stdout: golden.Str(row, "stdout"),
		Stderr: golden.Str(row, "stderr"),
	}, nil
}

func (f *checkerFake) httpOK(port int, path string, expect *int) (int, error) {
	var expectAny any
	if expect != nil {
		expectAny = *expect
	}
	f.record("http_ok", []any{port, path, expectAny})
	status, ok := f.http[strconv.Itoa(port)+"|"+path]
	if !ok {
		return -1, nil
	}
	return status, nil
}

func (f *checkerFake) safeLoad(text string) (any, error) {
	f.record("safe_load", text)
	if f.yamlError != "" {
		return nil, errors.New(f.yamlError)
	}
	return f.yamlData, nil
}

func (f *checkerFake) safeDump(value any) string {
	f.record("safe_dump", value)
	return deps.DumpYAML(value)
}

func (f *checkerFake) findCompose(root string) *string {
	f.record("find_compose", root)
	return f.composeFile
}

func (f *checkerFake) resolveCompose() []string {
	f.record("resolve_compose", true)
	return append([]string{}, f.resolve...)
}

func (f *checkerFake) withFile(base []string, composeFile *string) []string {
	baseAny := make([]any, 0, len(base))
	for _, item := range base {
		baseAny = append(baseAny, item)
	}
	var fileAny any
	if composeFile != nil && *composeFile != "" {
		fileAny = *composeFile
	}
	f.record("with_file", []any{baseAny, fileAny})
	out := append([]string{}, base...)
	if composeFile != nil && *composeFile != "" {
		out = append(out, "-f", *composeFile)
	}
	return out
}

func (f *checkerFake) composeHealthy(status string) (bool, []string) {
	f.record("compose_healthy", status)
	return f.healthy, f.bad
}

func (f *checkerFake) portReachable(port int) (bool, error) {
	f.record("port_reachable", port)
	return f.ports[strconv.Itoa(port)], nil
}

func (f *checkerFake) systemdRunning() (bool, error) {
	f.record("systemd_running", true)
	return f.systemd, nil
}

func (f *checkerFake) parsePodStates(text string) []verify.PodState {
	f.record("parse_pod_states", text)
	return podStatesOf(f.pods)
}

func (f *checkerFake) matchPods(pods []verify.PodState, app string) []verify.PodState {
	f.record("match_pods", []any{podStatesToAny(pods), app})
	return podStatesOf(f.matched)
}

func (f *checkerFake) verifyHelm(targets []models.HealthTarget) (bool, []string, error) {
	f.record("verify_helm", healthTargetsToAny(targets))
	return f.helmOK, f.helmLines, nil
}

func (f *checkerFake) deps() checker.Deps {
	return checker.Deps{
		Run:            f.run,
		HTTPOk:         f.httpOK,
		FS:             f,
		SafeLoad:       f.safeLoad,
		SafeDump:       f.safeDump,
		FindCompose:    f.findCompose,
		ResolveCompose: f.resolveCompose,
		WithFile:       f.withFile,
		ComposeHealthy: f.composeHealthy,
		PortReachable:  f.portReachable,
		SystemdRunning: f.systemdRunning,
		ParsePodStates: f.parsePodStates,
		MatchPods:      f.matchPods,
		VerifyHelm:     f.verifyHelm,
		PrepareProject: func(location string, destDir *string) (*models.ProjectProfile, error) {
			return nil, errors.New("金标用例不经过命令体（prepare_project 只在 RunCommand 里用）")
		},
		GateEnv: func(string) string { return "" },
	}
}

func newCheckerFake(c *pyjson.Object) *checkerFake {
	fake := &checkerFake{
		files:   map[string]string{},
		dirs:    map[string]bool{},
		http:    map[string]int{},
		ports:   map[string]bool{},
		healthy: true,
	}
	if fs := golden.Obj(golden.Value(c, "fs")); fs != nil {
		if files := golden.Obj(golden.Value(fs, "files")); files != nil {
			for _, field := range files.Fields() {
				fake.files[field.Key] = pyText(field.Value)
			}
		}
		for _, raw := range golden.Arr(fs, "dirs") {
			fake.dirs[pyText(raw)] = true
		}
	}
	for _, raw := range golden.Arr(c, "runs") {
		fake.runs = append(fake.runs, golden.Obj(raw))
	}
	if table := golden.Obj(golden.Value(c, "http")); table != nil {
		for _, field := range table.Fields() {
			fake.http[field.Key] = int(pyInt(field.Value))
		}
	}
	if table := golden.Obj(golden.Value(c, "ports")); table != nil {
		for _, field := range table.Fields() {
			fake.ports[field.Key] = boolValue(field.Value)
		}
	}
	for _, raw := range golden.Arr(c, "pods") {
		fake.pods = append(fake.pods, golden.Obj(raw))
	}
	for _, raw := range golden.Arr(c, "matched") {
		fake.matched = append(fake.matched, golden.Obj(raw))
	}
	fake.helmOK = true
	if golden.Has(c, "helm_ok") {
		fake.helmOK = golden.Bool(c, "helm_ok")
	}
	fake.helmLines = golden.StrList(c, "helm_lines")
	if table := golden.Obj(golden.Value(c, "compose_healthy")); table != nil {
		fake.healthy = golden.Bool(table, "healthy")
		fake.bad = golden.StrList(table, "bad")
	}
	fake.systemd = golden.Bool(c, "systemd_running")
	if golden.Has(c, "compose_file") {
		if value := golden.Value(c, "compose_file"); value != nil {
			text := pyText(value)
			fake.composeFile = &text
		}
	}
	fake.resolve = golden.StrList(c, "resolve_compose")
	if len(fake.resolve) == 0 {
		fake.resolve = []string{"docker", "compose"}
	}
	fake.yamlError = golden.Str(c, "yaml_error")
	fake.yamlData = golden.Value(c, "yaml")
	return fake
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────
func runCheckerCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake := newCheckerFake(c)
	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "constants":
		// 常量表不碰机器 → `calls` 必须为空表（与 regen 侧 `_c_constants` 对齐）。
		result = checker.Constants()
	case "init":
		path, err := checker.InitCheck(fake.deps(), checkerProfile(c))
		if err != nil {
			t.Fatalf("init 失败：%v", err)
		}
		result = pyjson.NewObjectFrom(pyjson.F("path", path))
	case "ci":
		path, err := checker.WriteCIWorkflow(fake.deps(), golden.Str(c, "root"))
		if err != nil {
			t.Fatalf("ci 失败：%v", err)
		}
		result = pyjson.NewObjectFrom(pyjson.F("path", path))
	case "run":
		ok, lines, err := checker.RunCheck(fake.deps(), golden.Str(c, "root"))
		if err != nil {
			t.Fatalf("run 失败：%v", err)
		}
		result = pyjson.NewObjectFrom(pyjson.F("ok", ok), pyjson.F("lines", strListToAny(lines)))
	default:
		t.Fatalf("未知 fn：%s", fn)
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", fake.callsOrEmpty()))
}

// checkerProfile 用**假画像**喂 `InitCheck`（与 regen 侧的 SimpleNamespace 假件同形）。
func checkerProfile(c *pyjson.Object) *models.ProjectProfile {
	spec := golden.Obj(golden.Value(c, "profile"))
	profile := &models.ProjectProfile{
		Root:         golden.Str(spec, "root"),
		DeployMethod: golden.Str(spec, "deploy_method"),
		LocalSteps:   golden.StrList(spec, "local_steps"),
	}
	for _, raw := range golden.Arr(spec, "health_targets") {
		row := golden.Obj(raw)
		profile.HealthTargets = append(profile.HealthTargets, models.HealthTarget{
			Port:         intPtrField(row, "port"),
			HTTPPath:     strPtrField(row, "http_path"),
			ServiceUnit:  strPtrField(row, "service_unit"),
			K8sApp:       strPtrField(row, "k8s_app"),
			K8sNamespace: strPtrField(row, "k8s_namespace"),
		})
	}
	return profile
}

// ── 取值小工具 ──────────────────────────────────────────────────────────────
func strPtrField(obj *pyjson.Object, key string) *string {
	if obj == nil || !golden.Has(obj, key) {
		return nil
	}
	value := golden.Value(obj, key)
	if value == nil {
		return nil
	}
	text := pyText(value)
	return &text
}

func intPtrField(obj *pyjson.Object, key string) *int {
	if obj == nil || !golden.Has(obj, key) {
		return nil
	}
	value := golden.Value(obj, key)
	if value == nil {
		return nil
	}
	out := int(pyInt(value))
	return &out
}

// boolValue 把 JSON 布尔折成 Go bool（照 Python 的真值口径：非零数字为真）。
func boolValue(value any) bool {
	if flag, ok := value.(bool); ok {
		return flag
	}
	if value == nil {
		return false
	}
	if number, ok := value.(interface{ String() string }); ok {
		return number.String() != "" && number.String() != "0"
	}
	return false
}

// pyText 把 JSON 标量折成 Go 字符串（金标里的路径/文本字段只有字符串）。
func pyText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// pyInt 把 JSON 数字折成 int64（json.Number 与 float64 两档都要认）。
func pyInt(value any) int64 {
	switch item := value.(type) {
	case float64:
		return int64(item)
	case int64:
		return item
	case int:
		return int64(item)
	}
	if number, ok := value.(interface{ String() string }); ok {
		if parsed, err := strconv.ParseInt(number.String(), 10, 64); err == nil {
			return parsed
		}
		if parsed, err := strconv.ParseFloat(number.String(), 64); err == nil {
			return int64(parsed)
		}
	}
	return 0
}

func strListToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func podStatesOf(rows []*pyjson.Object) []verify.PodState {
	out := make([]verify.PodState, 0, len(rows))
	for _, row := range rows {
		state := verify.PodState{
			Pod:           golden.Str(row, "pod"),
			Labels:        map[string]string{},
			Ready:         golden.Bool(row, "ready"),
			Restarts:      int(golden.Int(row, "restarts")),
			WaitingReason: golden.Str(row, "waiting_reason"),
			Phase:         golden.Str(row, "phase"),
		}
		if labels := golden.Obj(golden.Value(row, "labels")); labels != nil {
			for _, field := range labels.Fields() {
				state.Labels[field.Key] = pyText(field.Value)
				state.LabelOrder = append(state.LabelOrder, field.Key)
			}
		}
		out = append(out, state)
	}
	return out
}

func podStatesToAny(pods []verify.PodState) []any {
	out := make([]any, 0, len(pods))
	for _, pod := range pods {
		out = append(out, pod.ToDict())
	}
	return out
}

func healthTargetsToAny(targets []models.HealthTarget) []any {
	out := make([]any, 0, len(targets))
	for range targets {
		out = append(out, pyjson.NewObject())
	}
	return out
}
