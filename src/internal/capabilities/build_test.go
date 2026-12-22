package capabilities_test

import (
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// 整张能力表 + TTL 缓存的单测。
//
// 金标把那 33 条用例（`capabilities_cases` 17 + `cache_cases` 16）冻住了，这里补金标
// **看不见**的三件事：
//
//  1. **装配**：`BuildDeps` 的每一个注入点缺了就 panic（金标里它们永远是注入的，§10.4 第 43 条）；
//  2. **键序**：整张 caps 表与 engine 的字段顺序（`CanonicalString` 会排序，§10.4 第 49 条）；
//  3. **缓存语义**：命中要"换个副本 + from_cache=true"、且**命中时不再读时钟**（金标的
//     calls 钉住了时钟读的次数，这里把它落到真实现上）。

func stubBuildDeps() capabilities.BuildDeps {
	kbdeps, _ := stubKBDeps()
	return capabilities.BuildDeps{
		Runner: func(argv []string, timeout int) (int, string, error) {
			return 127, "command not found", nil
		},
		Host:    stubFormsDeps(),
		Resolve: func(key string, root *string, config map[string]any) (any, error) { return nil, nil },
		LLM: capabilities.LLMDeps{
			ProbeOllama: func(baseURL string, timeoutSeconds float64) bool { return false },
		},
		KB:           kbdeps,
		ContainerEnv: func() any { return map[string]any{"state": "ready", "ready": true} },
		CollectEnv:   func() any { return map[string]any{"system": "Linux"} },
		LoadConfig:   func() (any, error) { return map[string]any{}, nil },
		NowISO:       func() string { return "2026-01-02T03:04:05Z" },
		Monotonic:    func() float64 { return 100.0 },
		PID:          func() int { return 4242 },
		Version:      "9.9.9",
		Home:         "/opt/deployfix",
		State:        capabilities.NewBuildState(),
	}
}

// 装配守卫：`BuildDeps` 的每一项**一个都不能缺**（§10.4 第 43 条）。
//
// 每一个零值注入点都会静默给出假结论：没有 Runner → 容器形态恒 false、没有 Host.Which →
// systemd/helm/k8s 恒 false、没有 CollectEnv → 指纹恒空、没有 ContainerEnv → 容器环境恒缺失、
// 没有 State → 缓存静默失效、没有 NowISO/Version/Home → 表里出现空值。金标冻不住装配，
// 所以这里逐项钉住（缺哪个就必须点名哪个）。
func TestBuildRequiresEveryInjectionPoint(t *testing.T) {
	drops := map[string]func(d *capabilities.BuildDeps){
		"Runner":                func(d *capabilities.BuildDeps) { d.Runner = nil },
		"Host.Which":            func(d *capabilities.BuildDeps) { d.Host.Which = nil },
		"Host.FS":               func(d *capabilities.BuildDeps) { d.Host.FS = nil },
		"Host.Platform.System":  func(d *capabilities.BuildDeps) { d.Host.Platform.System = nil },
		"Host.Platform.Machine": func(d *capabilities.BuildDeps) { d.Host.Platform.Machine = nil },
		"Host.Platform.Release": func(d *capabilities.BuildDeps) { d.Host.Platform.Release = nil },
		"Host.Platform.PythonVersion": func(d *capabilities.BuildDeps) {
			d.Host.Platform.PythonVersion = nil
		},
		"Host.Platform.MacVer": func(d *capabilities.BuildDeps) { d.Host.Platform.MacVer = nil },
		"Host.Platform.Win32Ver": func(d *capabilities.BuildDeps) {
			d.Host.Platform.Win32Ver = nil
		},
		"Resolve":         func(d *capabilities.BuildDeps) { d.Resolve = nil },
		"LLM.ProbeOllama": func(d *capabilities.BuildDeps) { d.LLM.ProbeOllama = nil },
		"KB.ExpandUser":   func(d *capabilities.BuildDeps) { d.KB.ExpandUser = nil },
		"KB.FS":           func(d *capabilities.BuildDeps) { d.KB.FS = nil },
		"KB.SQLite":       func(d *capabilities.BuildDeps) { d.KB.SQLite = nil },
		"KB.FindSpec":     func(d *capabilities.BuildDeps) { d.KB.FindSpec = nil },
		"ContainerEnv":    func(d *capabilities.BuildDeps) { d.ContainerEnv = nil },
		"CollectEnv":      func(d *capabilities.BuildDeps) { d.CollectEnv = nil },
		"LoadConfig":      func(d *capabilities.BuildDeps) { d.LoadConfig = nil },
		"NowISO":          func(d *capabilities.BuildDeps) { d.NowISO = nil },
		"Monotonic":       func(d *capabilities.BuildDeps) { d.Monotonic = nil },
		"PID":             func(d *capabilities.BuildDeps) { d.PID = nil },
		"Version":         func(d *capabilities.BuildDeps) { d.Version = "" },
		"Home":            func(d *capabilities.BuildDeps) { d.Home = "" },
		"State":           func(d *capabilities.BuildDeps) { d.State = nil },
	}
	for name, drop := range drops {
		func() {
			deps := stubBuildDeps()
			drop(&deps)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("缺 %s 时应当 panic（装配缺口不许静默降级）", name)
				}
				if !strings.Contains(fmt.Sprint(recovered), name) {
					t.Fatalf("panic 文案应当点明缺的是 %s：%v", name, recovered)
				}
			}()
			_ = capabilities.Build(deps, capabilities.BuildOptions{Config: map[string]any{}})
		}()
	}
}

// 整张 caps 表的**键序**是契约（原样进 `/api/v1/capabilities`），`capabilities_missing`
// 是建完表**追加在末尾**的那一列；`engine` 的五个字段同理。
func TestBuildKeepsCapabilitiesKeyOrder(t *testing.T) {
	caps := capabilities.Build(stubBuildDeps(),
		capabilities.BuildOptions{Config: map[string]any{}})
	compareFieldOrder(t, "caps", fieldKeys(caps), []string{
		"protocol", "engine", "host", "container", "container_env", "forms", "services",
		"toolchains", "llm", "kb", "generated_at", "cache_ttl_s", "from_cache",
		"capabilities_missing",
	})
	engine, ok := caps.Get("engine")
	if !ok {
		t.Fatal("caps 少了 engine")
	}
	compareFieldOrder(t, "engine", fieldKeys(golden.Obj(engine)),
		[]string{"version", "pid", "started_at", "home", "api"})
}

// 缓存命中：回一份**副本**（把 `from_cache` 改成 true、`generated_at` 保持**首次生成**那一刻），
// 并且**不再读时钟**（`_now_iso` 一次都不调）。
//
// "副本"这一条只能这样验：若把缓存里那一份直接返回，命中时写 `from_cache=true` 会把**第一次
// 返回给调用方的那份对象**一起改掉（第一次的 from_cache 也会变成 true）。
func TestBuildCacheHitCopiesAndSkipsClock(t *testing.T) {
	deps := stubBuildDeps()
	nowCalls, monoCalls := 0, 0
	deps.NowISO = func() string {
		nowCalls++
		return "2026-01-02T03:04:05Z"
	}
	deps.Monotonic = func() float64 {
		monoCalls++
		return 100.0
	}
	opts := capabilities.BuildOptions{Config: map[string]any{"kb": map[string]any{"path": "/srv/kb"}}}

	first := capabilities.Build(deps, opts)
	if nowCalls != 2 { // started_at + generated_at
		t.Fatalf("首次构建该读两次时钟（started_at + generated_at），实际 %d", nowCalls)
	}
	if monoCalls != 1 { // 写缓存
		t.Fatalf("首次构建该读一次单调时钟（写入缓存），实际 %d", monoCalls)
	}

	second := capabilities.Build(deps, opts)
	if nowCalls != 2 {
		t.Fatalf("缓存命中**不该**再读时钟，实际共 %d 次", nowCalls)
	}
	if monoCalls != 2 {
		t.Fatalf("缓存命中该只多读一次单调时钟（比对 TTL），实际共 %d 次", monoCalls)
	}
	hitText := pyjson.CanonicalString(second)
	if !strings.Contains(hitText, `"from_cache":true`) {
		t.Fatalf("命中应当带上 from_cache=true：%s", hitText)
	}
	firstText := pyjson.CanonicalString(first)
	if strings.Contains(firstText, `"from_cache":true`) {
		t.Fatal("命中时改到了存起来的那一份（第一次的返回值被污染）")
	}
	if firstText == hitText {
		t.Fatal("命中与非命中不该逐字相同（from_cache 不同）")
	}
}

// 三个入参**只要有一个被注入**就一律现算、**一次缓存都不读写**（参考实现的 `injectable`：
// 单测里换了假 Runner 却读到真环境的缓存会错得莫名其妙）。
func TestBuildInjectedParamsBypassCache(t *testing.T) {
	deps := stubBuildDeps()
	monoCalls := 0
	deps.Monotonic = func() float64 {
		monoCalls++
		return 100.0
	}
	opts := capabilities.BuildOptions{
		Config: map[string]any{},
		Env:    map[string]any{"system": "Linux"}, // ← 注入 env 即"非真实环境"
	}
	for round := 0; round < 2; round++ {
		caps := capabilities.Build(deps, opts)
		if text := pyjson.CanonicalString(caps); strings.Contains(text, `"from_cache":true`) {
			t.Fatalf("注入入参时不该有缓存命中：%s", text)
		}
	}
	if monoCalls != 0 {
		t.Fatalf("注入入参时一次缓存都不该读写（单调时钟不该被调用），实际 %d 次", monoCalls)
	}
}

// `use_cache=False` 只影响缓存：仍然现算，且**不写缓存**（下一步再问还是现算）。
func TestBuildUseCacheFalseNeverStores(t *testing.T) {
	deps := stubBuildDeps()
	monoCalls := 0
	deps.Monotonic = func() float64 {
		monoCalls++
		return 100.0
	}
	disabled := false
	opts := capabilities.BuildOptions{Config: map[string]any{}, UseCache: &disabled}
	for round := 0; round < 2; round++ {
		caps := capabilities.Build(deps, opts)
		if text := pyjson.CanonicalString(caps); strings.Contains(text, `"from_cache":true`) {
			t.Fatalf("use_cache=False 时不该命中缓存：%s", text)
		}
	}
	if monoCalls != 0 {
		t.Fatalf("use_cache=False 时既不该读也不该写缓存，实际读了 %d 次", monoCalls)
	}
}

// `Invalidate` 清空缓存但**不动**首次调用时间（参考实现 `invalidate_cache` 只 clear
// `_CAPS_CACHE`）；清空之后必须重探。
func TestBuildStateInvalidateKeepsStartedAt(t *testing.T) {
	deps := stubBuildDeps()
	nows := []string{"2026-01-02T03:04:05Z", "2026-01-02T03:04:06Z", "2026-01-02T03:04:07Z"}
	index := 0
	deps.NowISO = func() string {
		value := nows[index]
		if index < len(nows)-1 {
			index++
		}
		return value
	}
	opts := capabilities.BuildOptions{Config: map[string]any{}}
	first := capabilities.Build(deps, opts)
	deps.State.Invalidate()
	second := capabilities.Build(deps, opts)

	startedOf := func(caps *pyjson.Object) string {
		engine, _ := caps.Get("engine")
		value, _ := golden.Obj(engine).Get("started_at")
		text, _ := value.(string)
		return text
	}
	if startedOf(first) != "2026-01-02T03:04:05Z" {
		t.Fatalf("首次构建该把 started_at 定在第一次读到的时钟上：%q", startedOf(first))
	}
	if startedOf(second) != startedOf(first) {
		t.Fatalf("invalidate_cache 不该重置首次调用时间：%q → %q", startedOf(first), startedOf(second))
	}
	if pyjson.CanonicalString(second) == pyjson.CanonicalString(first) {
		t.Fatal("invalidate 之后必须重探（generated_at 会变）")
	}
}

// 装配好之后能力表的基本口径（不该被"顺手优化"改掉）：探针全 127 → 容器后端 none，
// 且 `capabilities_missing` 里有容器那条 warn。
func TestBuildDegradesWhenNothingIsInstalled(t *testing.T) {
	caps := capabilities.Build(stubBuildDeps(),
		capabilities.BuildOptions{Config: map[string]any{}})
	container, _ := caps.Get("container")
	backend, _ := golden.Obj(container).Get("backend")
	if backend != "none" {
		t.Fatalf("探针全 127 时后端应当是 none，得到 %v", backend)
	}
	missing, _ := caps.Get("capabilities_missing")
	keys := []string{}
	for _, item := range golden.Arr(caps, "capabilities_missing") {
		// 缺项是普通 map（`Missing` 的返回值），不是保序对象。
		if entry, ok := item.(map[string]any); ok {
			keys = append(keys, fmt.Sprint(entry["key"]))
		}
	}
	if !containsString(keys, "container") {
		t.Fatalf("缺容器后端时 capabilities_missing 应当有 container 那条 warn：%v", missing)
	}
	if text := pyjson.CanonicalString(caps); !strings.Contains(text, `"protocol":1`) {
		t.Fatalf("protocol 必须是 v1（PROTOCOL_VERSION）：%s", text)
	}
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
