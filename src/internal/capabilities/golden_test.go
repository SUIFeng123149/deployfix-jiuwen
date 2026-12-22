package capabilities_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 能力表的金标（P2 第五～八块）。
//
// 前两组（`missing` / `advisories`）是**纯函数**（只读 caps、不做探测），金标完全由 cases 驱动、
// 不需要注入。第三组 `container` 是**探测面**：探测执行（假 runner，按 argv 命中罐头输出并
// **记录每次调用的 argv+timeout**）与环境变量都是注入的 —— 金标里既比函数的返回值，也比
// "探了哪几条命令"（探测命令本身也是契约）。
func TestGoldenCapabilities(t *testing.T) {
	cases, expected, err := golden.Load("capabilities")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		compareJSON(t, "SEV_RANK", stringMapToAny(capabilities.SeverityRank()),
			golden.Value(want, "SEV_RANK"))
	})

	t.Run("missing", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "missing"))
		for _, raw := range golden.Arr(cases, "missing_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := capabilities.Missing(capsOf(c))
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("advisories", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "advisories"))
		for _, raw := range golden.Arr(cases, "advisory_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := capabilities.Advisories(capsOf(c))
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("container", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "container"))
		for _, raw := range golden.Arr(cases, "container_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, containerCase(t, c), golden.Value(want, id))
		}
	})

	// 第三批：宿主 / Shell / 服务 / 工具链。这两组的注入面比容器那组宽（platform / which /
	// 文件系统 / geteuid / resolve），每次"读机器"都记进 calls —— 连**短路**都是契约
	// （`env_kind` 命中不读 `/proc/version`、`which` 失败不看 `/run/systemd/system`、
	// `allow_elevation = true` 不问 `geteuid`）。
	t.Run("host", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "host"))
		for _, raw := range golden.Arr(cases, "host_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, hostCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("toolchain", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "toolchain"))
		for _, raw := range golden.Arr(cases, "toolchain_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, toolchainCase(t, c), golden.Value(want, id))
		}
	})

	// 第四批：LLM / 知识库。注入面比前几批都野 —— 假 environ / 假 expanduser（HOME 属于
	// 跑测试那台机器）/ 假文件系统 / **假 sqlite3** / 假 `find_spec`，以及 `_probe_ollama`
	// （参考实现里它是**真网络调用**，金标里换成假件：一次都不许真连网）。
	t.Run("llm", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "llm"))
		for _, raw := range golden.Arr(cases, "llm_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, llmCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("kb", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "kb"))
		for _, raw := range golden.Arr(cases, "kb_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, kbCase(t, c), golden.Value(want, id))
		}
	})

	// 第五批：形态 / 整张能力表 / TTL 缓存。这一批吃前四批的**全部结论**，注入面也是并集
	// （外加 container_env / collect_env / 时钟 / 自身状态 / 用户配置）——
	// `capabilities` 组的三个入参都注入（**现算、不碰缓存**），`cache` 组反过来把三个入参
	// 全留空、把"读机器"的调用挂到模块级假件上，于是 TTL 行为（含"时钟读了几次"）进契约。
	t.Run("forms", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "forms"))
		for _, raw := range golden.Arr(cases, "forms_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, formsCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("capabilities", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "capabilities"))
		for _, raw := range golden.Arr(cases, "capabilities_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, buildCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("cache", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "cache"))
		for _, raw := range golden.Arr(cases, "cache_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, buildCase(t, c), golden.Value(want, id))
		}
	})
}

// containerCase 跑一条容器探测面用例 → `{"result": ..., "calls": [...]}`（与 regen 同形）。
func containerCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	run := fakeRunner(t, c, &calls)
	spec := tableOf(golden.Value(c, "spec"))
	environ := environOf(c)

	switch fn := golden.Str(c, "fn"); fn {
	case "version_of":
		return resultOf(capabilities.VersionOf(spec, golden.Str(c, "out")), calls)
	case "backend_state":
		state, version := capabilities.BackendState(spec, run)
		return resultOf([]any{state, version}, calls)
	case "compose_state":
		ok, version := capabilities.ComposeState(spec, run)
		return resultOf([]any{ok, version}, calls)
	case "remote_hint":
		return resultOf(capabilities.RemoteHint(spec, run, environ), calls)
	case "candidate_note":
		note := capabilities.CandidateNote(golden.Str(c, "key"), spec, golden.Str(c, "state"),
			golden.Bool(c, "remote_hint"))
		return resultOf(note, calls)
	case "container_caps":
		container, composeOK := capabilities.ContainerCaps(capabilities.ContainerDeps{
			Runner: run, Environ: environ})
		return resultOf(pyjson.NewObjectFrom(
			pyjson.F("container", container), pyjson.F("compose_ok", composeOK)), calls)
	case "load_backends":
		return resultOf(capabilities.LoadBackends().Dump(), calls)
	default:
		t.Fatalf("未知 fn：%q", fn)
		return nil
	}
}

func resultOf(result any, calls []any) *pyjson.Object {
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", calls))
}

// ── 第三批：宿主 / Shell / 服务 / 工具链 ──────────────────────────────────────

// hostCase 跑一条宿主 / Shell / 服务用例 → `{"result": ..., "calls": [...]}`（与 regen 同形）。
func hostCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := hostDepsFor(t, c, &calls)
	env := golden.Value(c, "env")
	config := tableOf(golden.Value(c, "config"))
	osName := golden.Str(c, "os_name")

	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "os_name":
		result = capabilities.OSName(deps, env)
	case "is_wsl":
		result = capabilities.IsWSL(deps, env)
	case "short_distro":
		result = capabilities.ShortDistro(golden.Str(c, "out"))
	case "distro":
		result = capabilities.Distro(deps, env, osName)
	case "shell":
		result = capabilities.Shell(deps.Environ, osName)
	case "elevation":
		result = capabilities.Elevation(deps, config)
	case "host":
		result = capabilities.Host(deps, env, config)
	case "pid1_is_systemd":
		result = capabilities.PID1IsSystemd(deps)
	case "systemd_available":
		result = capabilities.SystemdAvailable(deps)
	case "services":
		result = capabilities.Services(deps, env, osName)
	case "cli_present":
		result = capabilities.CLIPresent(deps, env, golden.Str(c, "name"))
	default:
		t.Fatalf("未知 fn：%q", fn)
	}
	return resultOf(result, calls)
}

// toolchainCase 跑一条工具链用例 → `{"result": ..., "calls": [...]}`（与 regen 同形）。
//
// `toolchains` **原样**递进去（`*pyjson.Object` = 保序，普通 map 会退化成按键排序）——
// 行的顺序是用户可见的。
func toolchainCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	resolve := fakeResolver(t, c, &calls)
	config := tableOf(golden.Value(c, "config"))

	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "toolchain_row":
		var value any
		switch {
		case golden.Has(c, "raw"):
			value = golden.Value(c, "raw")
		case golden.Has(c, "attrs"):
			value = attrsValue(golden.Obj(golden.Value(c, "attrs")))
		default:
			value = golden.Value(c, "value")
		}
		result = capabilities.ToolchainRow(golden.Str(c, "key"), value)
	case "resolve_row":
		result = capabilities.ResolveRow(golden.Str(c, "key"), config, resolve)
	case "toolchain_rows":
		result = capabilities.ToolchainRows(config, golden.Value(c, "toolchains"), resolve)
	default:
		t.Fatalf("未知 fn：%q", fn)
	}
	return resultOf(result, calls)
}

// ── 第四批：LLM / 知识库 ─────────────────────────────────────────────────────

// llmCase 跑一条 LLM 用例 → `{"result": ..., "calls": [...]}`（与 regen 同形）。
func llmCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	config := golden.Value(c, "config")
	environ := environOf(c)

	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "provider_configured":
		result = capabilities.ProviderConfigured(golden.Value(c, "provider"), environ,
			golden.Str(c, "name"))
	case "ollama_url":
		result = capabilities.OllamaURL(anyListOf(golden.Value(c, "providers")))
	case "llm":
		result = capabilities.LLM(
			capabilities.LLMDeps{ProbeOllama: probeOllamaOf(c, &calls)}, config, environ)
	default:
		t.Fatalf("未知 fn：%q", fn)
	}
	return resultOf(result, calls)
}

// kbCase 跑一条知识库用例 → `{"result": ..., "calls": [...]}`（与 regen 同形）。
//
// `kb_path` 这一条与 regen 一样只比 `str(path)`（Go 侧返回的就是那串文本）。
func kbCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := kbDepsFor(t, c, &calls)
	config := golden.Value(c, "config")

	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "kb_path":
		result = capabilities.KBPath(deps, config)
	case "kb_cases":
		result = capabilities.KBCases(deps, pytext.PosixPathNormalize(golden.Str(c, "path")))
	case "vector_deps":
		result = capabilities.VectorDepsAvailable(deps.FindSpec)
	case "kb":
		result = capabilities.KB(deps, config)
	default:
		t.Fatalf("未知 fn：%q", fn)
	}
	return resultOf(result, calls)
}

// probeOllamaOf 复刻 regen 的假 `_probe_ollama`：答案由用例的 `local_ollama` 决定，
// 每次探测的 `(base_url, timeout)` 都记进 calls（**真网络调用一次都不发生**）。
func probeOllamaOf(c *pyjson.Object, calls *[]any) capabilities.ProbeOllama {
	answer := golden.Bool(c, "local_ollama")
	return func(baseURL string, timeoutSeconds float64) bool {
		record(calls, pyjson.NewObjectFrom(
			pyjson.F("probe_ollama", []any{baseURL, timeoutSeconds})))
		return answer
	}
}

// kbDepsFor 按用例造一套注入件：expanduser / 假文件系统 / 假 sqlite3 / 假 find_spec，
// 每一次读取都记进 calls。
func kbDepsFor(t *testing.T, c *pyjson.Object, calls *[]any) capabilities.KBDeps {
	t.Helper()
	files := map[string]bool{}
	dirs := map[string]bool{}
	if fsSpec := golden.Obj(golden.Value(c, "fs")); fsSpec != nil {
		for _, item := range golden.Arr(fsSpec, "files") {
			if text, ok := item.(string); ok {
				files[text] = true
			}
		}
		for _, item := range golden.Arr(fsSpec, "dirs") {
			if text, ok := item.(string); ok {
				dirs[text] = true
			}
		}
	}

	spec := golden.Obj(golden.Value(c, "sqlite"))
	open := fakeKBDB{calls: calls}
	if spec != nil {
		open.connectRaise = golden.Bool(spec, "connect_raise")
		open.executeRaise = golden.Bool(spec, "execute_raise")
		open.row = anyListOf(golden.Value(spec, "row"))
	}

	deps := capabilities.KBDeps{
		ExpandUser: fakeExpandUser(calls),
		FS:         fakeKBFS{files: files, dirs: dirs, calls: calls},
		SQLite:     open,
		FindSpec:   specFinderOf(c, calls),
	}
	return deps
}

// fakeHomeDir 与 regen 的 `HOME_DIR` 对齐（假 expanduser 的家目录，机器无关）。
const fakeHomeDir = "/home/tester"

// fakeExpandUser 复刻 regen 的假 `os.path.expanduser`：只处理 `~` / `~/…`，入参进 calls。
func fakeExpandUser(calls *[]any) func(string) string {
	return func(raw string) string {
		record(calls, pyjson.NewObjectFrom(pyjson.F("expanduser", raw)))
		if raw == "~" {
			return fakeHomeDir
		}
		if strings.HasPrefix(raw, "~/") {
			return fakeHomeDir + raw[1:]
		}
		return raw
	}
}

// specFinderOf 复刻 regen 的假 `importlib.util.find_spec`：只按用例的表回答"装没装"，
// 并把**每次探测的模块名**记进 calls（`all(...)` 的短路因此可见）。
func specFinderOf(c *pyjson.Object, calls *[]any) capabilities.SpecFinder {
	table := golden.Obj(golden.Value(c, "find_spec"))
	return func(name string) bool {
		record(calls, pyjson.NewObjectFrom(pyjson.F("find_spec", name)))
		if table == nil {
			return false
		}
		return golden.Bool(table, name)
	}
}

// fakeKBFS 复刻 regen 的 `_FakeFS`（只认用例声明的文件与目录）。
type fakeKBFS struct {
	files map[string]bool
	dirs  map[string]bool
	calls *[]any
}

func (f fakeKBFS) IsFile(path string) bool {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("file", path)))
	return f.files[path]
}

func (f fakeKBFS) IsDir(path string) bool {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("dir", path)))
	return f.dirs[path]
}

// fakeKBDB 复刻 regen 的假 sqlite3：connect 可能失败；成功后的连接由 fakeKBCounter 兑现。
type fakeKBDB struct {
	calls        *[]any
	connectRaise bool
	executeRaise bool
	row          []any
}

func (f fakeKBDB) Open(dsn string) (capabilities.KBCounter, error) {
	record(f.calls, pyjson.NewObjectFrom(
		pyjson.F("sqlite", "connect"), pyjson.F("dsn", dsn), pyjson.F("uri", true)))
	if f.connectRaise {
		return nil, errors.New("connect boom")
	}
	return fakeKBCounter{calls: f.calls, executeRaise: f.executeRaise, row: f.row}, nil
}

type fakeKBCounter struct {
	calls        *[]any
	executeRaise bool
	row          []any
}

func (f fakeKBCounter) Count(sql string) (int64, bool, error) {
	record(f.calls, pyjson.NewObjectFrom(
		pyjson.F("sqlite", "execute"), pyjson.F("sql", sql)))
	if f.executeRaise {
		return 0, false, errors.New("execute boom")
	}
	if len(f.row) == 0 {
		return 0, false, nil // `fetchone()` 返回 None
	}
	value, _ := intOf(f.row[0])
	return int64(value), true, nil
}

func (f fakeKBCounter) Close() {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("sqlite", "close")))
}

// anyListOf 复刻 regen 的 `case.get(key) or []`：非列表 → 空表。
func anyListOf(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return []any{}
}

// ── 注入面（与 regen.py 的假件一一对应）───────────────────────────────────────
// regen 里的 `DEFAULT_PLATFORM`：用例没写的字段按这套给（金标只冻"读了什么"，
// 值本身由用例控制 —— 默认值只是省得每条用例都写全）。
const (
	defaultPlatformSystem   = "Linux"
	defaultPlatformMachine  = "x86_64"
	defaultPlatformRelease  = "6.8.0-45-generic"
	defaultPlatformPython   = "3.11.9"
	defaultPlatformMacVer   = "10.15.7"
	platformReadSystem      = "system"
	platformReadMachine     = "machine"
	platformReadRelease     = "release"
	platformReadPython      = "python_version"
	platformReadMacVer      = "mac_ver"
	platformReadWin32Ver    = "win32_ver"
	defaultEUID             = 1000
	hostMissingErrorMessage = "No such file or directory"
)

// hostDepsFor 按用例造一套注入件：which / 文件系统 / platform / euid 每次被调用都记进 calls。
func hostDepsFor(t *testing.T, c *pyjson.Object, calls *[]any) capabilities.HostDeps {
	t.Helper()
	whichTable := stringMapOf(golden.Obj(golden.Value(c, "which")))
	fsSpec := golden.Obj(golden.Value(c, "fs"))
	reads := map[string]string{}
	dirs := map[string]bool{}
	if fsSpec != nil {
		reads = stringMapOf(golden.Obj(golden.Value(fsSpec, "read")))
		for _, item := range golden.Arr(fsSpec, "dirs") {
			if text, ok := item.(string); ok {
				dirs[text] = true
			}
		}
	}
	platform := golden.Obj(golden.Value(c, "platform"))

	stringFn := func(name string, fallback string) func() string {
		return func() string {
			record(calls, pyjson.NewObjectFrom(pyjson.F("platform", name)))
			if platform != nil && golden.Has(platform, name) {
				return golden.Str(platform, name)
			}
			return fallback
		}
	}
	macVer := func() string {
		record(calls, pyjson.NewObjectFrom(pyjson.F("platform", platformReadMacVer)))
		if platform != nil && golden.Has(platform, platformReadMacVer) {
			if items := golden.Arr(platform, platformReadMacVer); len(items) > 0 {
				if text, ok := items[0].(string); ok {
					return text
				}
			}
			return ""
		}
		return defaultPlatformMacVer
	}
	win32Ver := func() []string {
		record(calls, pyjson.NewObjectFrom(pyjson.F("platform", platformReadWin32Ver)))
		if platform != nil && golden.Has(platform, platformReadWin32Ver) {
			return anyToStrings(golden.Arr(platform, platformReadWin32Ver))
		}
		return []string{"10", "10.0.19045", "SP0", "Multiprocessor Free"}
	}

	deps := capabilities.HostDeps{
		Which: func(name string) string {
			record(calls, pyjson.NewObjectFrom(pyjson.F("which", name)))
			return whichTable[name]
		},
		FS: fakeHostFS{reads: reads, dirs: dirs, calls: calls},
		Platform: capabilities.PlatformDeps{
			System:        stringFn(platformReadSystem, defaultPlatformSystem),
			Machine:       stringFn(platformReadMachine, defaultPlatformMachine),
			Release:       stringFn(platformReadRelease, defaultPlatformRelease),
			PythonVersion: stringFn(platformReadPython, defaultPlatformPython),
			MacVer:        macVer,
			Win32Ver:      win32Ver,
		},
		Environ: environOf(c),
	}
	// `euid`：缺省 = 非 root（1000）；`"absent"` = 本机没有 geteuid（Windows）→ 不注入（nil）。
	deps.EUID = func() (int, bool) {
		record(calls, pyjson.NewObjectFrom(pyjson.F("euid", true)))
		return defaultEUID, true
	}
	if value, ok := c.Get("euid"); ok {
		if text, isText := value.(string); isText && text == "absent" {
			deps.EUID = nil
		} else if number, isNumber := intOf(value); isNumber {
			value := number
			deps.EUID = func() (int, bool) {
				record(calls, pyjson.NewObjectFrom(pyjson.F("euid", true)))
				return value, true
			}
		}
	}
	return deps
}

// fakeHostFS 复刻 regen 的 `_FakeFS`：只认用例声明的文件与目录，其余读取报"文件不存在"。
type fakeHostFS struct {
	reads map[string]string
	dirs  map[string]bool
	calls *[]any
}

func (f fakeHostFS) ReadText(path string) (string, error) {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("read", path)))
	if text, ok := f.reads[path]; ok {
		return text, nil
	}
	return "", errors.New(hostMissingErrorMessage)
}

func (f fakeHostFS) IsDir(path string) bool {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("dir", path)))
	return f.dirs[path]
}

// fakeResolver 复刻 regen 的假 `toolchain.resolve`：按 key 给 Plan / None / 抛异常，
// 并记录 `(key, root=None, config)`。
func fakeResolver(t *testing.T, c *pyjson.Object, calls *[]any) capabilities.Resolver {
	t.Helper()
	plans := golden.Obj(golden.Value(c, "plans"))
	raises := golden.Obj(golden.Value(c, "raises"))
	asObject := golden.Str(c, "plan_as") == "obj"
	defaultPlan := golden.Value(c, "plan")
	hasDefault := golden.Has(c, "plan")

	return func(key string, root *string, config map[string]any) (any, error) {
		record(calls, pyjson.NewObjectFrom(pyjson.F("resolve", []any{key, nil, config})))
		if raises != nil {
			if message := golden.Str(raises, key); message != "" {
				return nil, raiseFrom(message)
			}
		}
		if plans != nil && golden.Has(plans, key) {
			return planValue(asObject, golden.Value(plans, key)), nil
		}
		if hasDefault {
			return planValue(asObject, defaultPlan), nil
		}
		return nil, nil
	}
}

// planValue 按用例的 `plan_as` 决定 Plan 的形态：`obj` → 带属性的对象（`getattr` 那条路），
// 否则原样（dict 那条路）。
func planValue(asObject bool, value any) any {
	if !asObject || value == nil {
		return value
	}
	return attrsValue(golden.Obj(value))
}

// attrsValue 把金标里的 `attrs` 造成"带属性的对象"（= Python 的 `types.SimpleNamespace`）：
// **只放出现过的字段**（`{"kind": null}` 与 `{}` 必须能分开 —— 前者 `str(None)` = `"None"`），
// 字段名首字母大写（Go 的导出字段，`pyGetAttr` 大小写不敏感地认）。
func attrsValue(obj *pyjson.Object) any {
	if obj == nil {
		return nil
	}
	fields := []reflect.StructField{}
	values := []any{}
	for _, field := range obj.Fields() {
		fields = append(fields, reflect.StructField{
			Name: exportedFieldName(field.Key),
			Type: reflect.TypeOf((*any)(nil)).Elem(),
		})
		values = append(values, field.Value)
	}
	value := reflect.New(reflect.StructOf(fields)).Elem()
	for index, item := range values {
		if item == nil {
			continue // `any` 字段的零值就是 nil
		}
		value.Field(index).Set(reflect.ValueOf(item))
	}
	return value.Interface()
}

// exportedFieldName 把 JSON 里的 key 变成合法的导出字段名（本批只有 kind/detail/installable）。
func exportedFieldName(key string) string {
	if key == "" {
		return "Field"
	}
	return strings.ToUpper(key[:1]) + key[1:]
}

func record(calls *[]any, entry *pyjson.Object) { *calls = append(*calls, entry) }

// raiseFrom 复刻 regen 的 `_raise_from`：`"RuntimeError: boom"` → 异常的消息是 `boom`
// （**类型名不进文案** —— 参考实现写的是 `f"…：{exc}"`，`str(exc)` 只有消息），
// 没有 `": "` 时消息为空串（Python 的 `partition` 语义）。
//
// `KeyError` 多一层：Python 的 `str(KeyError(x))` 是 **`repr(x)`**（金标
// `resolve_row_keyerror` 冻的是 `"'maven'"`）。Go 的错误只带消息，所以由**注入侧**（这个假
// resolver）把那段文本造出来 —— 真表下 `toolchain.resolve` 只会抛 `RuntimeError`
// （表读不出来）与 `OSError`，这一条纯粹是补"模板 + 消息"的口径。
func raiseFrom(text string) error {
	name, message, _ := strings.Cut(text, ": ")
	if name == "KeyError" {
		message = pytext.Repr(message)
	}
	return errors.New(message)
}

func stringMapOf(obj *pyjson.Object) map[string]string {
	out := map[string]string{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		if text, ok := field.Value.(string); ok {
			out[field.Key] = text
		}
	}
	return out
}

func anyToStrings(items []any) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// intOf 认 JSON 数字（金标一律走 json.Number）与 Go 的 int。
func intOf(value any) (int, bool) {
	switch item := value.(type) {
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number), true
		}
	case int:
		return item, true
	case int64:
		return int(item), true
	}
	return 0, false
}

// fakeRunner 复刻 regen 里的假 runner：按 argv 命中罐头输出，`raise` 条目让 runner 报错
// （Go 侧对应"注入的 runner 抛异常"），未命中走 `probe_default`（缺省 = 命令不存在）。
func fakeRunner(t *testing.T, c *pyjson.Object, calls *[]any) capabilities.Runner {
	t.Helper()
	table := map[string]*pyjson.Object{}
	for _, raw := range golden.Arr(c, "probes") {
		probe := golden.Obj(raw)
		table[argvKey(golden.StrList(probe, "argv"))] = probe
	}
	fallback := golden.Obj(golden.Value(c, "probe_default"))
	// 参考侧的 DEFAULT_PROBE（用例没写 probe_default 时的口径）。
	defaultRC, defaultOut := int64(127), "command not found"

	return func(argv []string, timeout int) (int, string, error) {
		*calls = append(*calls, pyjson.NewObjectFrom(
			pyjson.F("argv", anyFromStrings(argv)), pyjson.F("timeout", timeout)))
		entry := table[argvKey(argv)]
		if entry == nil {
			entry = fallback
		}
		if entry == nil {
			return int(defaultRC), defaultOut, nil
		}
		if message := golden.Str(entry, "raise"); message != "" {
			return 0, "", errors.New(message)
		}
		return int(golden.Int(entry, "rc")), golden.Str(entry, "out"), nil
	}
}

func argvKey(argv []string) string { return strings.Join(argv, "\x00") }

func anyFromStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// tableOf 把金标里的对象折成 Go 侧 `map[string]any`（spec 在生产里就是 TOML 解出来的 map）。
func tableOf(value any) map[string]any {
	out, _ := asAny(value).(map[string]any)
	if out == nil {
		return map[string]any{}
	}
	return out
}

func environOf(c *pyjson.Object) map[string]string {
	out := map[string]string{}
	if obj := golden.Obj(golden.Value(c, "environ")); obj != nil {
		for _, field := range obj.Fields() {
			if text, ok := field.Value.(string); ok {
				out[field.Key] = text
			}
		}
	}
	return out
}

// capsOf 把用例里的 `caps` **保序**交给被测代码（参考实现按字典插入序遍历 toolchains，
// 所以这里把 `*pyjson.Object` 原样递进去；null / 缺省 → nil）。
func capsOf(c *pyjson.Object) any {
	return golden.Value(c, "caps")
}

func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText == wantText {
		return
	}
	t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
}

func asAny(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = asAny(field.Value)
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, asAny(entry))
		}
		return out
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number)
		}
		if number, err := item.Float64(); err == nil {
			return number
		}
		return item.String()
	}
	return value
}

func stringMapToAny(table map[string]int) map[string]any {
	out := map[string]any{}
	for key, value := range table {
		out[key] = value
	}
	return out
}

// ── 第五批：形态 / 整张能力表 / TTL 缓存 ─────────────────────────────────────
//
// 与 regen 的假件一一对应：假 runner / 假 environ / 假 which / 假文件系统 / 假 platform /
// 假 euid / 假 resolver / 假 sqlite / 假 find_spec / 假 expanduser / 假 Ollama 探测
// （前四批）+ 假 container_env / 假 collect_env / 假用户配置 / **假时钟** / 假自身状态。

const (
	// 与 regen.py 的 `FAKE_PID` / `FAKE_VERSION` / `FAKE_HOME` / `DEFAULT_NOW` 对齐。
	fakePID      = 4242
	fakeVersion  = "9.9.9"
	fakeHomePath = "/opt/deployfix"
	fakeNow      = "2026-01-02T03:04:05Z"
)

// formsCase 跑一条形态用例 → `{"result": ..., "calls": [...]}`（与 regen 同形）。
func formsCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := hostDepsFor(t, c, &calls)
	result := capabilities.Forms(deps, golden.Value(c, "env"), golden.Str(c, "os_name"),
		golden.Bool(c, "is_wsl"), golden.Value(c, "container"), golden.Bool(c, "compose_ok"),
		golden.Value(c, "services"), golden.Value(c, "toolchains"))
	return resultOf(result, calls)
}

// buildCase 跑一条整张能力表 / 缓存用例 → `{"result": ..., "calls": [...]}`（与 regen 同形）。
//
// 三种 `fn`：`build`（三个入参都注入 → 现算）、`script`（三个入参全留空 → 走缓存，按 steps
// 依次 build / invalidate）、`cache_key`（纯函数，一次机器读取都没有）。
func buildCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	switch fn := golden.Str(c, "fn"); fn {
	case "build":
		calls := []any{}
		deps, _ := buildDepsFor(t, c, &calls)
		opts := buildOptionsOf(c)
		opts.Runner = deps.Runner // 参考实现：`runner=make_runner(case)`（注入 → 不碰缓存）
		result := capabilities.Build(deps, opts)
		return resultOf(result, calls)
	case "script":
		calls := []any{}
		deps, state := buildDepsFor(t, c, &calls)
		steps := []any{}
		for _, raw := range golden.Arr(c, "steps") {
			step := golden.Obj(raw)
			if golden.Str(step, "op") == "invalidate" {
				state.Invalidate()
				record(&calls, pyjson.NewObjectFrom(pyjson.F("invalidate_cache", true)))
				steps = append(steps, nil)
				continue
			}
			// env=runner=toolchains=None（缓存路径的唯一入口），可逐步覆盖 config / ttl_s /
			// use_cache / started_at。
			opts := buildOptionsOf(mergeObjects(c, step))
			opts.Env, opts.Runner, opts.Toolchains = nil, nil, nil
			steps = append(steps, capabilities.Build(deps, opts))
		}
		return resultOf(steps, calls)
	case "cache_key":
		cfg := golden.Value(c, "config")
		if cfg == nil {
			cfg = map[string]any{}
		}
		return resultOf(capabilities.CacheKey(cfg), []any{})
	default:
		t.Fatalf("未知 fn：%q", fn)
		return nil
	}
}

// buildDepsFor 按用例造一整套"整张能力表"的注入件（前四批的假件 + 六个整表部件）。
func buildDepsFor(t *testing.T, c *pyjson.Object, calls *[]any) (capabilities.BuildDeps, *capabilities.BuildState) {
	t.Helper()
	state := capabilities.NewBuildState()
	if value := golden.Str(c, "started_at_global"); value != "" {
		state.SetStartedAt(value)
	}
	configSource := golden.Value(c, "config_source")
	deps := capabilities.BuildDeps{
		Runner:  fakeRunner(t, c, calls),
		Host:    hostDepsFor(t, c, calls),
		Resolve: fakeResolver(t, c, calls),
		LLM:     capabilities.LLMDeps{ProbeOllama: probeOllamaOf(c, calls)},
		KB:      kbDepsFor(t, c, calls),
		ContainerEnv: func() any {
			value := golden.Value(c, "container_env")
			if value == nil {
				return map[string]any{} // regen 的 `case.get("container_env") or {}`
			}
			return value
		},
		CollectEnv: func() any {
			if value, present := c.Get("collect_env"); present {
				return value
			}
			return golden.Value(c, "env") // regen 的 `_make_env(case)`
		},
		LoadConfig: func() (any, error) {
			record(calls, pyjson.NewObjectFrom(pyjson.F("load_config", true)))
			if !golden.Has(c, "config_source") {
				t.Fatalf("用例少了 config_source：金标不该读真用户配置")
			}
			if configSource == "raise" {
				return nil, errors.New("配置坏了")
			}
			return configSource, nil
		},
		NowISO:    nowSeqOf(c, calls),
		Monotonic: monotonicSeqOf(c, calls),
		PID:       func() int { return int(pidOf(c)) },
		Version:   strOr(c, "version", fakeVersion),
		Home:      strOr(c, "home", fakeHomePath),
		State:     state,
	}
	return deps, state
}

// buildOptionsOf 复刻 `build_capabilities` 的入参口径（指针字段区分"没给"与"给了零值"）。
func buildOptionsOf(c *pyjson.Object) capabilities.BuildOptions {
	opts := capabilities.BuildOptions{
		Config:     golden.Value(c, "config"),
		Env:        golden.Value(c, "env"),
		Toolchains: golden.Value(c, "toolchains"),
	}
	if golden.Has(c, "started_at") {
		value := golden.Str(c, "started_at")
		opts.StartedAt = &value
	}
	if golden.Has(c, "use_cache") {
		value := truthyOf(golden.Value(c, "use_cache"))
		opts.UseCache = &value
	}
	if value, present := c.Get("ttl_s"); present && value != nil {
		seconds := floatOf(value)
		opts.TTLSeconds = &seconds
	}
	return opts
}

// nowSeqOf 复刻 regen 的假 `_now_iso`：按 `now` 序列取值（用尽后停在最后一个），每次读进 calls。
func nowSeqOf(c *pyjson.Object, calls *[]any) func() string {
	values := golden.StrList(c, "now")
	if len(values) == 0 {
		values = []string{fakeNow}
	}
	cursor := 0
	return func() string {
		value := values[cursor]
		if cursor < len(values)-1 {
			cursor++
		}
		record(calls, pyjson.NewObjectFrom(pyjson.F("now_iso", value)))
		return value
	}
}

// monotonicSeqOf 复刻 regen 的假 `time.monotonic`（TTL 的唯一时间源，**读了几次也进 calls**）。
func monotonicSeqOf(c *pyjson.Object, calls *[]any) func() float64 {
	values := []float64{}
	for _, raw := range golden.Arr(c, "monotonic") {
		values = append(values, floatOf(raw))
	}
	if len(values) == 0 {
		values = []float64{100.0}
	}
	cursor := 0
	return func() float64 {
		value := values[cursor]
		if cursor < len(values)-1 {
			cursor++
		}
		record(calls, pyjson.NewObjectFrom(pyjson.F("monotonic", value)))
		return value
	}
}

// mergeObjects 复刻 regen 的 `{**case, **step}`（step 的字段覆盖 case 的同名字段）。
func mergeObjects(base *pyjson.Object, over *pyjson.Object) *pyjson.Object {
	merged := pyjson.NewObjectFrom(base.Fields()...)
	if over == nil {
		return merged
	}
	for _, field := range over.Fields() {
		merged.Set(field.Key, field.Value)
	}
	return merged
}

func pidOf(c *pyjson.Object) int64 {
	if _, present := c.Get("pid"); present {
		return golden.Int(c, "pid")
	}
	return fakePID
}

// strOr 取字符串字段（缺省 → fallback；`null` 也算缺省 —— 与 regen 的 `case.get(k, default)` 一致）。
func strOr(c *pyjson.Object, key string, fallback string) string {
	if value, present := c.Get(key); present && value != nil {
		if text, ok := value.(string); ok {
			return text
		}
	}
	return fallback
}

// floatOf 认金标里的数字（json.Number）与 Go 的浮点。
func floatOf(value any) float64 {
	switch item := value.(type) {
	case json.Number:
		if number, err := item.Float64(); err == nil {
			return number
		}
	case float64:
		return item
	case int:
		return float64(item)
	case int64:
		return float64(item)
	}
	return 0
}

// truthyOf 复刻 Python 的 `bool(x)`（用例里只用到 false / 0 这类字面量）。
func truthyOf(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		number, err := item.Float64()
		return err != nil || number != 0
	}
	return true
}
