package toolchain_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/toolchain"
)

func TestGoldenToolchain(t *testing.T) {
	cases, expected, err := golden.Load("toolchain")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		compareJSON(t, "SPECS_FILE", toolchain.SpecsFileName, golden.Value(want, "SPECS_FILE"))
		compareJSON(t, "PROBE_TIMEOUT_S", toolchain.ProbeTimeoutS,
			golden.Value(want, "PROBE_TIMEOUT_S"))
		compareJSON(t, "DEFAULT_TOOLS_DIR", toolchain.DefaultToolsDir,
			golden.Value(want, "DEFAULT_TOOLS_DIR"))
		compareJSON(t, "WRAPPER_FILES", stringMapToAny(toolchain.WrapperFiles),
			golden.Value(want, "WRAPPER_FILES"))
		compareJSON(t, "NEED_MAP", needMapToAny(), golden.Value(want, "NEED_MAP"))
		labels := map[string]any{}
		for _, kind := range []string{"wrapper", "host", "user", "install", "container", "none",
			"weird"} {
			plan := &toolchain.Plan{Key: "k", Title: "t", Kind: kind}
			labels[kind] = plan.Label()
		}
		compareJSON(t, "PLAN_LABELS", labels, golden.Value(want, "PLAN_LABELS"))
	})

	t.Run("load_specs", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "load_specs"))
		for _, raw := range golden.Arr(cases, "load_specs_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := loadSpecsCase(t, c)
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("specs", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "specs"))
		for _, raw := range golden.Arr(cases, "specs_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, specsCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("tools_dir", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "tools_dir"))
		for _, raw := range golden.Arr(cases, "tools_dir_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, toolsDirCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("version", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "version"))
		for _, raw := range golden.Arr(cases, "version_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, versionCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("platform", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "platform"))
		for _, raw := range golden.Arr(cases, "platform_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, platformCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("urls", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "urls"))
		for _, raw := range golden.Arr(cases, "urls_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, urlsCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("probe", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "probe"))
		for _, raw := range golden.Arr(cases, "probe_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, probeCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("installed", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "installed"))
		for _, raw := range golden.Arr(cases, "installed_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, installedCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("resolve", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "resolve"))
		for _, raw := range golden.Arr(cases, "resolve_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, resolveCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("project", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "project"))
		for _, raw := range golden.Arr(cases, "project_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, projectCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("plan", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "plan"))
		for _, raw := range golden.Arr(cases, "plan_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			plan := &toolchain.Plan{Key: "k", Title: "t", Kind: golden.Str(c, "kind")}
			var result any
			switch fn := golden.Str(c, "fn"); fn {
			case "plan_ok":
				result = plan.OK()
			case "plan_label":
				result = plan.Label()
			default:
				t.Fatalf("未知 fn：%q", fn)
			}
			compareJSON(t, id, resultOf(result, nil), golden.Value(want, id))
		}
	})
}

// ── 逐组用例 ─────────────────────────────────────────────────────────────────

// loadSpecsCase 真读仓库里那份表（`_SPECS` 的 loader 也只读它）。
func loadSpecsCase(t *testing.T, _ *pyjson.Object) *pyjson.Object {
	t.Helper()
	specs, err := toolchain.LoadSpecs()
	if err != nil {
		t.Fatalf("真读工具链表失败：%v", err)
	}
	return resultOf(pyjson.NewObjectFrom(
		pyjson.F("keys", stringsToAny(specs.Keys)),
		pyjson.F("reads", 1), // 真读一次（regen 那边同样是"例外放行"的计数）
		pyjson.F("specs", specs.Dump()),
	), nil)
}

func specsCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	reads := 0
	state := toolchain.NewSpecsState(func() (toolchain.Specs, error) {
		reads++
		return toolchain.LoadSpecs()
	})
	if seeded := seedSpecsFor(t, c); seeded != nil {
		state.Seed(*seeded)
	}
	once := func() *pyjson.Object {
		if golden.Str(c, "op") == "get_spec" {
			spec, err := state.Get(golden.Str(c, "key"))
			if err != nil {
				t.Fatalf("get_spec 失败：%v", err)
			}
			var dumped any
			if spec != nil {
				dumped = spec.Dump()
			}
			return pyjson.NewObjectFrom(pyjson.F("reads", reads), pyjson.F("spec", dumped))
		}
		specs, err := state.Specs()
		if err != nil {
			t.Fatalf("specs() 失败：%v", err)
		}
		return pyjson.NewObjectFrom(
			pyjson.F("keys", stringsToAny(specs.Keys)), pyjson.F("reads", reads))
	}
	result := once()
	for repeat := int(golden.Int(c, "repeat")); repeat > 1; repeat-- {
		result = once()
	}
	result.Set("reads_total", reads)
	return resultOf(result, nil)
}

func toolsDirCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := depsFor(t, c, &calls)
	config := configOf(c)
	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "tools_dir":
		result = toolchain.ToolsDir(deps, config)
	case "shim_dir":
		result = toolchain.ShimDir(deps, config)
	case "install_dir":
		result = toolchain.InstallDir(deps, specFor(t, c), config)
	default:
		t.Fatalf("未知 fn：%q", fn)
	}
	return resultOf(result, calls)
}

func versionCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "parse_version":
		result = intsToAny(toolchain.ParseVersion(pyTextValue(golden.Value(c, "text"))))
	case "version_ok":
		result = toolchain.VersionOK(pyTextValue(golden.Value(c, "version")),
			golden.Str(c, "minimum"))
	default:
		t.Fatalf("未知 fn：%q", fn)
	}
	return resultOf(result, nil)
}

func platformCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := depsFor(t, c, &calls)
	osToken, archToken := toolchain.PlatformTokens(deps, golden.Str(c, "platform_name"),
		golden.Str(c, "spec_key"))
	return resultOf([]any{osToken, archToken}, calls)
}

func urlsCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := depsFor(t, c, &calls)
	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "urls_for":
		result = stringsToAny(toolchain.URLsFor(deps, specFor(t, c), golden.Str(c, "version"),
			golden.Str(c, "platform_name")))
	case "supported_versions":
		result = stringsToAny(toolchain.SupportedVersions(specFor(t, c)))
	default:
		t.Fatalf("未知 fn：%q", fn)
	}
	return resultOf(result, calls)
}

func probeCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := depsFor(t, c, &calls)
	spec := specFor(t, c)
	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "probe_version":
		var exe *string
		if golden.Has(c, "exe") {
			value := golden.Str(c, "exe")
			exe = &value
		}
		result = stringOrNil(toolchain.ProbeVersion(deps, spec, exe))
	case "host_tool":
		probe := toolchain.HostTool(deps, spec)
		result = []any{stringOrNil(probe.Exe), stringOrNil(probe.Version)}
	default:
		t.Fatalf("未知 fn：%q", fn)
	}
	return resultOf(result, calls)
}

func installedCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := depsFor(t, c, &calls)
	result := stringOrNil(toolchain.InstalledTool(deps, specFor(t, c), configOf(c)))
	return resultOf(result, calls)
}

func resolveCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := depsFor(t, c, &calls)
	plan, err := toolchain.Resolve(deps, golden.Str(c, "key"), rootOf(c), configOf(c),
		resolveOptions(t, c))
	if err != nil {
		t.Fatalf("Resolve 报错：%v", err)
	}
	var result any
	if plan != nil {
		result = plan.Dump()
	}
	return resultOf(result, calls)
}

func projectCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	calls := []any{}
	deps := depsFor(t, c, &calls)
	// `host` 在这一组是"按 key 给的探测结果"（regen 直接把它交给 resolve_for_project）。
	host := map[string]toolchain.HostProbe{}
	if value := golden.Value(c, "host"); value != nil {
		if table, ok := deepValue(value).(map[string]any); ok {
			for key, item := range table {
				host[key] = hostProbeOf(item)
			}
		}
	}
	plans, err := toolchain.ResolveForProject(deps, rootOf(c), configOf(c),
		golden.Str(c, "local_hint"), resolveOptions(t, c), host)
	if err != nil {
		t.Fatalf("ResolveForProject 报错：%v", err)
	}
	out := []any{}
	for _, plan := range plans {
		out = append(out, plan.Dump())
	}
	return resultOf(out, calls)
}

// ── 假件（与 regen 的注入面一一对应）──────────────────────────────────────────

const testHomeDir = "/home/tester"

func depsFor(t *testing.T, c *pyjson.Object, calls *[]any) toolchain.Deps {
	t.Helper()
	return depsForBase(t, c, calls, newFakeTree(c, calls))
}

func depsForBase(t *testing.T, c *pyjson.Object, calls *[]any, tree *fakeTree) toolchain.Deps {
	t.Helper()
	whichTable := map[string]string{}
	if table := golden.Obj(golden.Value(c, "which")); table != nil {
		for _, field := range table.Fields() {
			if text, ok := field.Value.(string); ok {
				whichTable[field.Key] = text
			}
		}
	}
	platform := map[string]string{"system": "Linux", "machine": "x86_64"}
	if table := golden.Obj(golden.Value(c, "platform")); table != nil {
		for _, field := range table.Fields() {
			if text, ok := field.Value.(string); ok {
				platform[field.Key] = text
			}
		}
	}
	environ := map[string]string{}
	if table := golden.Obj(golden.Value(c, "environ")); table != nil {
		for _, field := range table.Fields() {
			if text, ok := field.Value.(string); ok {
				environ[field.Key] = text
			}
		}
	}
	hostOS := "linux"
	if text := golden.Str(c, "host_os"); text != "" {
		hostOS = text
	}
	pathSep := ":"
	if text := golden.Str(c, "pathsep"); text != "" {
		pathSep = text
	}
	runner := runnerFor(t, c, calls)

	state := toolchain.NewSpecsState(toolchain.LoadSpecs)
	if seeded := seedSpecsFor(t, c); seeded != nil {
		state.Seed(*seeded)
	}
	return toolchain.Deps{
		Which: func(name string) string {
			record(calls, pyjson.NewObjectFrom(pyjson.F("which", name)))
			return whichTable[name]
		},
		FS:        tree,
		WriteFS:   tree,
		ReadBytes: tree.readBytes,
		ReadText:  tree.readText,
		Chmod:     tree.chmod,
		StatMode:  tree.statMode,
		Downloader: func(url, dest string, timeout int) error {
			// 生产默认关着闸门；单测里不直接调它（install 组用用例给的假下载器）。
			record(calls, pyjson.NewObjectFrom(pyjson.F("download", []any{url, dest, timeout})))
			return errors.New("测试里的 deps.Downloader 不该被直接调用")
		},
		FetchText: fetchTextFor(c, calls),
		Extractor: fakeExtractor{c: c, tree: tree, calls: calls},
		ExpandUser: func(path string) string {
			record(calls, pyjson.NewObjectFrom(pyjson.F("expanduser", path)))
			switch {
			case path == "~":
				return testHomeDir
			case len(path) > 2 && path[:2] == "~/":
				return testHomeDir + path[1:]
			}
			return path
		},
		Platform: toolchain.PlatformDeps{
			System: func() string {
				record(calls, pyjson.NewObjectFrom(pyjson.F("platform", "system")))
				return platform["system"]
			},
			Machine: func() string {
				record(calls, pyjson.NewObjectFrom(pyjson.F("platform", "machine")))
				return platform["machine"]
			},
		},
		Runner: runner,
		Specs:  state,
		HostOS: func() string {
			record(calls, pyjson.NewObjectFrom(pyjson.F("host_os", true)))
			return hostOS
		},
		CRLF: func(paths []string) []string {
			record(calls, pyjson.NewObjectFrom(pyjson.F("crlf", stringsToAny(paths))))
			return paths
		},
		Environ: func(key string) string {
			record(calls, pyjson.NewObjectFrom(pyjson.F("environ", key)))
			return environ[key]
		},
		PathSep: pathSep,
	}
}

func runnerFor(t *testing.T, c *pyjson.Object, calls *[]any) toolchain.Runner {
	t.Helper()
	probes := map[string]*pyjson.Object{}
	for _, raw := range golden.Arr(c, "probes") {
		item := golden.Obj(raw)
		if item == nil {
			continue
		}
		probes[argvKey(golden.StrList(item, "argv"))] = item
	}
	defaultProbe := golden.Obj(golden.Value(c, "probe_default"))
	return func(argv []string, timeout int) ([]byte, []byte, error) {
		record(calls, pyjson.NewObjectFrom(
			pyjson.F("argv", stringsToAny(argv)), pyjson.F("timeout", timeout)))
		item := probes[argvKey(argv)]
		if item == nil {
			item = defaultProbe
		}
		if item == nil {
			return nil, nil, nil
		}
		if message := golden.Str(item, "raise"); message != "" {
			return nil, nil, raiseFrom(message)
		}
		return blobOf(item, "stdout", "stdout_b"), blobOf(item, "stderr", "stderr_b"), nil
	}
}

func blobOf(item *pyjson.Object, textKey string, bytesKey string) []byte {
	if golden.Has(item, bytesKey) {
		items, _ := golden.Value(item, bytesKey).([]any)
		out := make([]byte, 0, len(items))
		for _, entry := range items {
			switch number := entry.(type) {
			case interface{ Int64() (int64, error) }:
				if value, err := number.Int64(); err == nil {
					out = append(out, byte(value))
				}
			}
		}
		return out
	}
	if text := golden.Str(item, textKey); text != "" || golden.Has(item, textKey) {
		return []byte(text)
	}
	return nil
}

func seedSpecsFor(t *testing.T, c *pyjson.Object) *toolchain.Specs {
	t.Helper()
	if overrides := golden.Obj(golden.Value(c, "spec")); overrides != nil {
		key := golden.Str(c, "key")
		if key == "" {
			key = golden.Str(c, "spec_key")
		}
		if key == "" {
			key = "maven"
		}
		merged := mergeSpec(t, baseSpec(t, golden.Str(c, "spec_key")), overrides)
		return &toolchain.Specs{Keys: []string{key}, Items: map[string]*toolchain.Spec{key: merged}}
	}
	if table := golden.Obj(golden.Value(c, "seed")); table != nil {
		specs := &toolchain.Specs{Keys: []string{}, Items: map[string]*toolchain.Spec{}}
		for _, field := range table.Fields() {
			overrides := golden.Obj(field.Value)
			base := golden.Str(overrides, "_base")
			spec := mergeSpec(t, baseSpec(t, base), overrides)
			specs.Keys = append(specs.Keys, field.Key)
			specs.Items[field.Key] = spec
		}
		return specs
	}
	return nil
}

func specFor(t *testing.T, c *pyjson.Object) *toolchain.Spec {
	t.Helper()
	key := golden.Str(c, "spec_key")
	if key == "" {
		key = "maven"
	}
	base := baseSpec(t, key)
	if overrides := golden.Obj(golden.Value(c, "spec")); overrides != nil {
		return mergeSpec(t, base, overrides)
	}
	return base
}

var realSpecs = func() toolchain.Specs {
	specs, err := toolchain.LoadSpecs()
	if err != nil {
		panic("装载工具链表失败：" + err.Error())
	}
	return specs
}()

func baseSpec(t *testing.T, key string) *toolchain.Spec {
	t.Helper()
	if key == "" {
		key = "maven"
	}
	spec, ok := realSpecs.Get(key)
	if !ok {
		t.Fatalf("真表里没有 %q 这条 spec", key)
	}
	return spec
}

func mergeSpec(t *testing.T, base *toolchain.Spec, overrides *pyjson.Object) *toolchain.Spec {
	t.Helper()
	copied := *base
	copied.Requires = append([]string{}, base.Requires...)
	copied.Probe = append([]string{}, base.Probe...)
	copied.URLs = append([]string{}, base.URLs...)
	copied.VersionURLs = append([]toolchain.VersionURLs{}, base.VersionURLs...)
	for _, field := range overrides.Fields() {
		switch field.Key {
		case "_base":
			// 本文件自己的指令（选 base spec），不是 spec 字段
		case "key":
			copied.Key = golden.Str(overrides, "key")
		case "title":
			copied.Title = golden.Str(overrides, "title")
		case "version":
			copied.Version = golden.Str(overrides, "version")
		case "min_version":
			copied.MinVersion = golden.Str(overrides, "min_version")
		case "requires":
			copied.Requires = golden.StrList(overrides, "requires")
		case "archive":
			copied.Archive = golden.Str(overrides, "archive")
		case "strip_components":
			copied.StripComponents = int(golden.Int(overrides, "strip_components"))
		case "bin":
			copied.Bin = golden.Str(overrides, "bin")
		case "executable":
			copied.Executable = golden.Str(overrides, "executable")
		case "version_re":
			copied.VersionRe = golden.Str(overrides, "version_re")
		case "probe":
			copied.Probe = golden.StrList(overrides, "probe")
		case "sha512":
			copied.SHA512 = golden.Str(overrides, "sha512")
		case "urls":
			copied.URLs = golden.StrList(overrides, "urls")
		case "container_image":
			copied.ContainerImage = golden.Str(overrides, "container_image")
		case "container_tool":
			copied.ContainerTool = golden.Str(overrides, "container_tool")
		case "container_home":
			copied.ContainerHome = golden.Str(overrides, "container_home")
		default:
			t.Fatalf("用例里出现了未支持的 spec 覆盖字段 %q（补进 mergeSpec 或改用例）", field.Key)
		}
	}
	return &copied
}

// ── resolve 那两组的入参 ─────────────────────────────────────────────────────

func resolveOptions(t *testing.T, c *pyjson.Object) toolchain.ResolveOptions {
	t.Helper()
	opts := toolchain.ResolveOptions{}
	if golden.Has(c, "host") {
		opts.Host = ptrTo(hostProbeOf(golden.Value(c, "host")))
	}
	if golden.Has(c, "docker_available") {
		value := golden.Bool(c, "docker_available")
		opts.DockerAvailable = &value
	}
	if value := golden.Value(c, "runtime_ok"); value != nil {
		table, _ := deepValue(value).(map[string]any)
		opts.RuntimeOK = map[string]bool{}
		for key, item := range table {
			opts.RuntimeOK[key] = item == true
		}
	}
	return opts
}

// hostProbeOf 把 `[exe, version]`（两段都可能是 null）折成 `HostProbe`。
func hostProbeOf(value any) toolchain.HostProbe {
	items, _ := deepValue(value).([]any)
	probe := toolchain.HostProbe{}
	if len(items) > 0 {
		if text, ok := items[0].(string); ok {
			probe.Exe = &text
		}
	}
	if len(items) > 1 {
		if text, ok := items[1].(string); ok {
			probe.Version = &text
		}
	}
	return probe
}

func rootOf(c *pyjson.Object) *string {
	if !golden.Has(c, "root") {
		return nil
	}
	text, ok := golden.Value(c, "root").(string)
	if !ok {
		return nil
	}
	return &text
}

func configOf(c *pyjson.Object) map[string]any {
	value := golden.Value(c, "config")
	if value == nil {
		return nil
	}
	table, _ := value.(*pyjson.Object)
	if table == nil {
		return nil
	}
	out := make(map[string]any, table.Len())
	for _, field := range table.Fields() {
		out[field.Key] = deepValue(field.Value)
	}
	return out
}

func deepValue(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		if item == nil {
			return nil
		}
		out := make(map[string]any, item.Len())
		for _, field := range item.Fields() {
			out[field.Key] = deepValue(field.Value)
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, deepValue(entry))
		}
		return out
	}
	return value
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func resultOf(result any, calls []any) *pyjson.Object {
	if calls == nil {
		calls = []any{}
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", calls))
}

func record(calls *[]any, entry *pyjson.Object) {
	if calls != nil {
		*calls = append(*calls, entry)
	}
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

func raiseFrom(text string) error {
	name, message, found := strings.Cut(text, ": ")
	if !found {
		name, message = text, ""
	}
	if name == "KeyError" {
		message = pytext.Repr(message)
	}
	return errors.New(message)
}

func pyTextValue(value any) *string {
	switch item := value.(type) {
	case nil:
		return nil
	case string:
		return &item
	case json.Number:
		text := item.String()
		return &text
	case bool:
		text := "False"
		if item {
			text = "True"
		}
		return &text
	}
	return nil
}

func stringsToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func intsToAny(items []int) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func stringMapToAny(items map[string]string) map[string]any {
	out := make(map[string]any, len(items))
	for key, value := range items {
		out[key] = value
	}
	return out
}

func needMapToAny() map[string]any {
	out := make(map[string]any, len(toolchain.NeedMap))
	for key, need := range toolchain.NeedMap {
		out[key] = map[string]any{
			"requires": stringsToAny(need.Requires),
			"tools":    stringsToAny(need.Tools),
		}
	}
	return out
}

func stringOrNil(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func ptrTo(value toolchain.HostProbe) *toolchain.HostProbe { return &value }

func argvKey(argv []string) string {
	out := ""
	for _, item := range argv {
		out += "\x00" + item
	}
	return out
}
