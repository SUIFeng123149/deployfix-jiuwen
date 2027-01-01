package deps_test

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/deps"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pyyaml"
)

func TestGoldenDeps(t *testing.T) {
	cases, expected, err := golden.Load("deps")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = liveHomeReplace(cases)
	allowed, err := golden.LoadAllowed("deps")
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
		got := runDepsCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, shortenDeps(wantCanon, 1600),
				shortenDeps(gotCanon, 1600))
		}
	}
	if seen != 128 {
		t.Errorf("金标里共有 128 条用例，实际遍历到 %d 条", seen)
	}
}

func shortenDeps(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

func liveHomeReplace(cases *pyjson.Object) *pyjson.Object {
	return replaceDepsValue(cases, 0)
}

func replaceDepsPlaceholders(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceDepsValue(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceDepsPlaceholders(field.Key), replaceDepsAny(field.Value, depth+1))
	}
	return out
}

func replaceDepsAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceDepsPlaceholders(typed)
	case *pyjson.Object:
		return replaceDepsValue(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceDepsAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 假件 ────────────────────────────────────────────────────────────────────

type depsFake struct {
	files      map[string]string
	dirs       map[string]bool
	glob       map[[2]string][]string
	unreadable map[string]bool
	unwritable map[string]bool

	runs    map[string]depsRun
	runFail map[string]bool

	resolve []string

	ports   map[string][]bool
	portHit map[string]int

	clock float64

	calls []*pyjson.Object
}

type depsRun struct {
	code           int
	stdout, stderr string
}

func depsRunOf(row *pyjson.Object) depsRun {
	if row == nil {
		return depsRun{}
	}
	return depsRun{code: int(golden.Int(row, "rc")), stdout: golden.Str(row, "stdout"),
		stderr: golden.Str(row, "stderr")}
}

// ── FS 原语 ────────────────────────────────────────────────────────────────

func (f *depsFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *depsFake) Rglob(root string, pattern string) []string {
	f.record(pyjson.F("rglob", []any{root, pattern}))
	items := f.glob[[2]string{root, pattern}]
	out := make([]string, 0, len(items))
	out = append(out, items...)
	return out
}

func (f *depsFake) IsFile(path string) bool {
	f.record(pyjson.F("is_file", path))
	_, present := f.files[path]
	return present && !f.unreadable[path]
}

func (f *depsFake) IsDir(path string) bool {
	f.record(pyjson.F("is_dir", path))
	return f.dirs[path]
}

func (f *depsFake) Exists(path string) bool {
	f.record(pyjson.F("exists", path))
	_, asFile := f.files[path]
	return asFile || f.dirs[path]
}

func (f *depsFake) ReadText(path string) (string, error) {
	f.record(pyjson.F("read_text", path))
	if f.unreadable[path] {
		return "", os.ErrNotExist
	}
	text, present := f.files[path]
	if !present {
		return "", os.ErrNotExist
	}
	return text, nil
}

func (f *depsFake) WriteText(path string, text string) error {
	f.record(pyjson.F("write_text", []any{path, text}))
	if f.unwritable[path] {
		return os.ErrPermission
	}
	f.files[path] = text
	return nil
}

func (f *depsFake) MkdirAll(path string) error {
	f.record(pyjson.F("mkdir", []any{path, true, true}))
	if f.unwritable[path] {
		return os.ErrPermission
	}
	f.dirs[path] = true
	return nil
}

// ── 其它原语 ───────────────────────────────────────────────────────────────

func (f *depsFake) run(argv []string, timeoutSeconds int) (*deps.RunResult, error) {
	args := make([]any, 0, len(argv))
	for _, item := range argv {
		args = append(args, item)
	}
	f.record(pyjson.F("run", args), pyjson.F("timeout", timeoutSeconds),
		pyjson.F("cwd", nil), pyjson.F("env", nil))
	key := strings.Join(argv, " ")
	if f.runFail[key] {
		return nil, os.ErrPermission
	}
	spec, present := f.runs[key]
	if !present {
		return &deps.RunResult{Code: 0}, nil
	}
	return &deps.RunResult{Code: spec.code, Stdout: spec.stdout, Stderr: spec.stderr}, nil
}

func (f *depsFake) resolveCompose() []string {
	f.record(pyjson.F("resolve_compose", true))
	return append([]string{}, f.resolve...)
}

func (f *depsFake) portReachable(port int, timeoutSeconds float64) bool {
	f.record(pyjson.F("port_reachable", []any{port, timeoutSeconds}))
	key := strconv.Itoa(port)
	sequence := f.ports[key]
	if len(sequence) == 0 {
		sequence = []bool{false}
	}
	index := f.portHit[key]
	f.portHit[key] = index + 1
	if index >= len(sequence) {
		index = len(sequence) - 1
	}
	return sequence[index]
}

func (f *depsFake) sleep(seconds float64) {
	f.record(pyjson.F("sleep", seconds))
	f.clock += seconds
}

func (f *depsFake) monotonic() float64 {
	f.record(pyjson.F("monotonic", f.clock))
	return f.clock
}

func (f *depsFake) deps() deps.Deps {
	return deps.Deps{
		FS:             f,
		Run:            f.run,
		ResolveCompose: f.resolveCompose,
		PortReachable:  f.portReachable,
		Sleep:          f.sleep,
		Monotonic:      f.monotonic,
		GateEnv:        func(string) string { return "1" },
	}
}

func newDepsFake(c *pyjson.Object) *depsFake {
	f := &depsFake{
		files: map[string]string{}, dirs: map[string]bool{},
		glob: map[[2]string][]string{},
		runs: map[string]depsRun{}, runFail: map[string]bool{},
		ports: map[string][]bool{}, portHit: map[string]int{},
		unreadable: map[string]bool{}, unwritable: map[string]bool{},
		resolve: []string{"docker", "compose"}}
	if table := golden.Obj(golden.Value(c, "fs")); table != nil {
		if files := golden.Obj(golden.Value(table, "files")); files != nil {
			for _, field := range files.Fields() {
				f.files[field.Key] = asDepsString(field.Value)
			}
		}
		for _, raw := range golden.Arr(table, "dirs") {
			f.dirs[asDepsString(raw)] = true
		}
		for _, raw := range golden.Arr(table, "glob") {
			triple := golden.Arr(pyjson.NewObjectFrom(pyjson.F("v", raw)), "v")
			if len(triple) != 3 {
				continue
			}
			items := []string{}
			for _, hit := range golden.Arr(pyjson.NewObjectFrom(pyjson.F("v", triple[2])), "v") {
				items = append(items, asDepsString(hit))
			}
			f.glob[[2]string{asDepsString(triple[0]), asDepsString(triple[1])}] = items
		}
		for _, raw := range golden.Arr(table, "unreadable") {
			f.unreadable[asDepsString(raw)] = true
		}
		for _, raw := range golden.Arr(table, "unwritable") {
			f.unwritable[asDepsString(raw)] = true
		}
	}
	if table := golden.Obj(golden.Value(c, "runs")); table != nil {
		for _, field := range table.Fields() {
			f.runs[field.Key] = depsRunOf(golden.Obj(field.Value))
		}
	}
	for _, raw := range golden.Arr(c, "run_raise") {
		f.runFail[asDepsString(raw)] = true
	}
	if values := golden.Arr(c, "resolve"); len(values) > 0 {
		f.resolve = nil
		for _, raw := range values {
			f.resolve = append(f.resolve, asDepsString(raw))
		}
	}
	if table := golden.Obj(golden.Value(c, "ports")); table != nil {
		for _, field := range table.Fields() {
			sequence := []bool{}
			for _, raw := range golden.Arr(pyjson.NewObjectFrom(pyjson.F("v", field.Value)), "v") {
				value, _ := raw.(bool)
				sequence = append(sequence, value)
			}
			f.ports[field.Key] = sequence
		}
	}
	f.clock = depsFloatOr(c, "now", 0)
	return f
}

func depsFloatOr(c *pyjson.Object, key string, fallback float64) float64 {
	value := golden.Value(c, key)
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed
		}
	case float64:
		return typed
	}
	return fallback
}

func asDepsString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func depsDependencyOf(row *pyjson.Object) deps.Dependency {
	if row == nil {
		return deps.Dependency{}
	}
	return deps.Dependency{
		Kind:     golden.Str(row, "kind"),
		Port:     int(golden.Int(row, "port")),
		Database: golden.Str(row, "database"),
		User:     golden.Str(row, "user"),
		Password: golden.Str(row, "password"),
		Version:  golden.Str(row, "version"),
		Source:   golden.Str(row, "source"),
		Host:     golden.Str(row, "host"),
	}
}

func depsDependencyList(c *pyjson.Object, key string) []deps.Dependency {
	out := []deps.Dependency{}
	for _, raw := range golden.Arr(c, key) {
		out = append(out, depsDependencyOf(golden.Obj(raw)))
	}
	return out
}

func depsDependencyObjects(items []deps.Dependency) []any {
	out := []any{}
	for _, item := range items {
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("kind", item.Kind), pyjson.F("port", item.Port),
			pyjson.F("database", item.Database), pyjson.F("user", item.User),
			pyjson.F("password", item.Password), pyjson.F("version", item.Version),
			pyjson.F("source", item.Source), pyjson.F("host", item.Host),
			pyjson.F("host_is_local", item.HostIsLocal())))
	}
	return out
}

func runDepsCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake := newDepsFake(c)
	engine := fake.deps()
	switch fn := golden.Str(c, "fn"); fn {
	case "parse_simple_kv":
		pairs := deps.ParseSimpleKV(golden.Str(c, "raw"))
		rows := []any{}
		for _, pair := range pairs {
			rows = append(rows, []any{pair[0], pair[1]})
		}
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("kv", rows)))

	case "host_is_local":
		results := []any{}
		for _, raw := range golden.Arr(c, "hosts") {
			host := asDepsString(raw)
			results = append(results, []any{host, deps.Dependency{Host: host}.HostIsLocal()})
		}
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("results", results)))

	case "scan_spring_configs":
		items := deps.ScanSpringConfigs(engine, golden.Str(c, "root"))
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("deps", depsDependencyObjects(items))))

	case "scan_maven_pom":
		items := deps.ScanMavenPom(engine, golden.Str(c, "root"))
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("deps", depsDependencyObjects(items))))

	case "scan_requirements":
		items := deps.ScanRequirements(engine, golden.Str(c, "root"))
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("deps", depsDependencyObjects(items))))

	case "scan_node_deps":
		items, err := deps.ScanNodeDeps(engine, golden.Str(c, "root"))
		if err != nil {
			return depsCase(fake, nil)
		}
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("deps", depsDependencyObjects(items))))

	case "detect_dependencies":
		items, err := deps.DetectDependencies(engine, golden.Str(c, "root"),
			golden.Str(c, "stack"), depsStrOr(c, "deploy_method", "local"))
		if err != nil {
			return depsCase(fake, nil)
		}
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("deps", depsDependencyObjects(items))))

	case "merge_prefer_exact":
		items := deps.MergePreferExact(depsDependencyList(c, "exact"), depsDependencyList(c, "hints"))
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("deps", depsDependencyObjects(items))))

	case "dedupe":
		items := deps.Dedupe(depsDependencyList(c, "deps"))
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("deps", depsDependencyObjects(items))))

	case "compose_path_for":
		return depsCase(fake, pyjson.NewObjectFrom(
			pyjson.F("path", deps.ComposePathFor(golden.Str(c, "root")))))

	case "service_block":
		var hostBase *int
		if golden.Has(c, "host_base") && golden.Value(c, "host_base") != nil {
			value := int(golden.Int(c, "host_base"))
			hostBase = &value
		}
		name := depsStrOr(c, "service_name", golden.Str(c, "kind"))
		block, err := deps.ServiceBlock(golden.Str(c, "kind"),
			depsDependencyOf(golden.Obj(golden.Value(c, "dep"))), name, hostBase)
		if err != nil {
			return depsCase(fake, nil)
		}
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("block", block)))

	case "generate_deps_compose":
		out := golden.Str(c, "out")
		text, err := deps.GenerateDepsCompose(engine, depsDependencyList(c, "deps"), out)
		if err != nil {
			return depsCase(fake, nil)
		}
		var order any
		if written, ok := fake.files[out]; ok {
			order = depsServiceOrder(t, written)
		}
		return depsCase(fake, pyjson.NewObjectFrom(
			pyjson.F("path", out), pyjson.F("text", text), pyjson.F("service_order", order)))

	case "wait_port":
		ok := deps.WaitPort(engine, int(golden.Int(c, "port")), depsFloatOr(c, "timeout_s", 90))
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("ok", ok)))

	case "ensure_deps":
		ready, err := deps.EnsureDeps(engine, depsDependencyList(c, "deps"), golden.Str(c, "root"))
		if err != nil {
			return depsCase(fake, nil)
		}
		lines := []any{}
		for _, line := range ready {
			lines = append(lines, line)
		}
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("ready", lines)))

	case "down_deps":
		text, err := deps.DownDeps(engine, golden.Str(c, "root"))
		if err != nil {
			return depsCase(fake, nil)
		}
		return depsCase(fake, pyjson.NewObjectFrom(pyjson.F("text", text)))

	case "constants":
		return depsCase(fake, depsConstants())

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

func depsCase(fake *depsFake, result *pyjson.Object) *pyjson.Object {
	callsAny := make([]any, 0, len(fake.calls))
	for _, item := range fake.calls {
		callsAny = append(callsAny, item)
	}
	if result == nil {
		result = pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", callsAny))
}

func depsStrOr(c *pyjson.Object, key string, fallback string) string {
	if !golden.Has(c, key) {
		return fallback
	}
	return golden.Str(c, key)
}

func emptyDepsFake() *depsFake {
	return &depsFake{
		files: map[string]string{}, dirs: map[string]bool{},
		glob: map[[2]string][]string{}, runs: map[string]depsRun{}, runFail: map[string]bool{},
		ports: map[string][]bool{}, portHit: map[string]int{},
		unreadable: map[string]bool{}, unwritable: map[string]bool{},
		resolve: []string{"docker", "compose"}}
}

func depsServiceOrder(t *testing.T, text string) any {
	t.Helper()
	value, err := pyyaml.SafeLoad(text)
	if err != nil {
		t.Fatalf("解析落盘的 compose 文本失败：%v", err)
	}
	document := golden.Obj(value)
	if document == nil {
		t.Fatalf("落盘的 compose 文本不是映射：%q", text)
	}
	services := golden.Obj(golden.Value(document, "services"))
	if services == nil {
		t.Fatalf("落盘的 compose 文本里没有 services：%q", text)
	}
	order := []any{}
	for _, field := range services.Fields() {
		order = append(order, field.Key)
	}
	return order
}

func depsConstants() *pyjson.Object { return deps.Constants() }
