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

// `deps/*`（`detect.py` 322 行 + `manager.py` 226 行）金标重放（P2 第二十三块）。
//
// 冻的是**依赖编排的四类判据**：
//
//  1. 静态探测：什么配置算出哪一条依赖、**顺序**、`host_is_local`、精确项与提示项的合并；
//  2. compose 模板：16 类依赖的环境变量 / 端口 / 健康检查（镜像与端口来自 `internal/services`）；
//  3. **落盘的字节形状**（`deployfix-deps.yml` 会被提交进仓库、被 `docker compose -f` 直接读）
//     —— 缩进、序列位置、空容器的 flow 形状、每个标量用不用引号、**80 列的折行**；
//  4. **端口递增**（同 kind 第二实例 `3306→3307`、服务名 `mysql→mysql1`、
//     kafka 的 `ADVERTISED_LISTENERS` 跟着宿主端口走）与起停/等待的 argv、轮询次数。
//
// **注入面**（与 regen 侧一一对应）：假子进程（argv + 超时 + cwd + env 逐字进 `calls`）/
// 假时钟（`monotonic` + `sleep` 逐字进 `calls`）/ 假 compose 命令解析 / 假端口探测
// （port + timeout）/ 假文件系统（读**写**两面 + `rglob` + `exists`）。
// `GateEnv` 一律"全开"—— 金标重放走的是**注入的假件**，生产闸门由 `assembly_test.go`
// 的哨兵单测单独钉。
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

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧：`<LIVE_HOME>` → 固定的 `/home/tester`、`<REAL_HOME>` → **跑 regen 那台机器**的真 home，
// 掩码之后两者都变成 `<HOME>`。Go 侧把两个占位符都换成 `<HOME>`（**键与值都要换** ——
// `fs.files` 的键就是路径本身），于是两侧比的是**掩码之后**的文本（§10.4 第 124 条）。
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
	// `cwd` / `env` 记 `null` —— 参考实现那两处 `subprocess.run` **没有**传它们
	// （§10.4 第 136 条：没有对应物的调用选项照参考实现写死）。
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

// deps 组装注入面（`GateEnv` 全开 —— 金标重放走假件，闸门由装配守卫单独钉）。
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

// ── 逐条用例 ────────────────────────────────────────────────────────────────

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

// depsCase 把结果与 `calls` 折成一条金标行（`result == nil` 表示"这一条必须报错"）。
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

// emptyDepsFake 造一个"什么文件都没有"的假件（顺序类单测用 —— 不读真盘、不写真盘）。
func emptyDepsFake() *depsFake {
	return &depsFake{
		files: map[string]string{}, dirs: map[string]bool{},
		glob: map[[2]string][]string{}, runs: map[string]depsRun{}, runFail: map[string]bool{},
		ports: map[string][]bool{}, portHit: map[string]int{},
		unreadable: map[string]bool{}, unwritable: map[string]bool{},
		resolve: []string{"docker", "compose"}}
}

// depsServiceOrder 从落盘文本里取 `services` 的键序 —— 用**真的 YAML 解析**那一份
// （`internal/pyyaml`），而不是在测试里手搓一个解析器（§10.4 第 133 条同族）。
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

// depsConstants 走**生产的那一份** `deps.Constants()`（§10.4 第 133 条：
// 注册表 / 常量表这类东西，测试要重放生产那一份，否则测的是"测试自己的那张表"）。
func depsConstants() *pyjson.Object { return deps.Constants() }
