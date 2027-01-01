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

func anyListOf(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return []any{}
}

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

func planValue(asObject bool, value any) any {
	if !asObject || value == nil {
		return value
	}
	return attrsValue(golden.Obj(value))
}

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

func fakeRunner(t *testing.T, c *pyjson.Object, calls *[]any) capabilities.Runner {
	t.Helper()
	table := map[string]*pyjson.Object{}
	for _, raw := range golden.Arr(c, "probes") {
		probe := golden.Obj(raw)
		table[argvKey(golden.StrList(probe, "argv"))] = probe
	}
	fallback := golden.Obj(golden.Value(c, "probe_default"))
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

const (
	// 与 regen.py 的 `FAKE_PID` / `FAKE_VERSION` / `FAKE_HOME` / `DEFAULT_NOW` 对齐。
	fakePID      = 4242
	fakeVersion  = "9.9.9"
	fakeHomePath = "/opt/deployfix"
	fakeNow      = "2026-01-02T03:04:05Z"
)

func formsCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := hostDepsFor(t, c, &calls)
	result := capabilities.Forms(deps, golden.Value(c, "env"), golden.Str(c, "os_name"),
		golden.Bool(c, "is_wsl"), golden.Value(c, "container"), golden.Bool(c, "compose_ok"),
		golden.Value(c, "services"), golden.Value(c, "toolchains"))
	return resultOf(result, calls)
}

func buildCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	switch fn := golden.Str(c, "fn"); fn {
	case "build":
		calls := []any{}
		deps, _ := buildDepsFor(t, c, &calls)
		opts := buildOptionsOf(c)
		opts.Runner = deps.Runner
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

func strOr(c *pyjson.Object, key string, fallback string) string {
	if value, present := c.Get(key); present && value != nil {
		if text, ok := value.(string); ok {
			return text
		}
	}
	return fallback
}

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
