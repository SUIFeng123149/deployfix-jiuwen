package capabilities

import (
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"sync"

	"deployfix/src/internal/protocol"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// DefaultCapsTTLSeconds 能力表缓存的默认 TTL（`_DEFAULT_CAPS_TTL_S`，逐字）。
const DefaultCapsTTLSeconds = 30.0

// cacheKeyFields 是"影响结论"的配置段（`_cache_key` 的键序，随后按键排序序列化）。
var cacheKeyFields = []string{"kb", "toolchain", "llm", "sandbox", "mirror"}

// cacheEntry 一条缓存：写入时的单调时钟读数 + 那份能力表（TTL 比较用它）。
type cacheEntry struct {
	at   float64
	caps *pyjson.Object
}

type BuildState struct {
	mu        sync.Mutex
	cache     map[string]cacheEntry
	startedAt *string
}

func NewBuildState() *BuildState {
	return &BuildState{cache: map[string]cacheEntry{}}
}

func (s *BuildState) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cache = map[string]cacheEntry{}
}

func (s *BuildState) SetStartedAt(value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startedAt = &value
}

func (s *BuildState) StartedAt() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.startedAt == nil {
		return "", false
	}
	return *s.startedAt, true
}

func (s *BuildState) lookup(key string) (cacheEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.cache[key]
	return entry, ok
}

func (s *BuildState) store(key string, entry cacheEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cache[key] = entry
}

func (s *BuildState) startedAtOrSet(now func() string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.startedAt == nil {
		value := now()
		s.startedAt = &value
	}
	return *s.startedAt
}

type BuildDeps struct {
	// 前四批的五个探测面（逐个都用各自的 require() 兜底）。
	Runner  Runner
	Host    HostDeps
	Resolve Resolver
	LLM     LLMDeps
	KB      KBDeps

	ContainerEnv func() any
	// CollectEnv 是 `env=None` 时的环境指纹注入点（`env/fingerprint.py::collect_env`）。
	CollectEnv func() any
	LoadConfig func() (any, error)

	NowISO    func() string
	Monotonic func() float64
	PID       func() int
	Version   string
	Home      string

	// State 是缓存 + 首次调用时间（`_CAPS_CACHE` / `_STARTED_AT`）。
	State *BuildState
}

func (d BuildDeps) require() BuildDeps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Runner == nil, "Runner")
	add(d.Host.Which == nil, "Host.Which")
	add(d.Host.FS == nil, "Host.FS")
	add(d.Host.Platform.System == nil, "Host.Platform.System")
	add(d.Host.Platform.Machine == nil, "Host.Platform.Machine")
	add(d.Host.Platform.Release == nil, "Host.Platform.Release")
	add(d.Host.Platform.PythonVersion == nil, "Host.Platform.PythonVersion")
	add(d.Host.Platform.MacVer == nil, "Host.Platform.MacVer")
	add(d.Host.Platform.Win32Ver == nil, "Host.Platform.Win32Ver")
	add(d.Resolve == nil, "Resolve")
	add(d.LLM.ProbeOllama == nil, "LLM.ProbeOllama")
	add(d.KB.ExpandUser == nil, "KB.ExpandUser")
	add(d.KB.FS == nil, "KB.FS")
	add(d.KB.SQLite == nil, "KB.SQLite")
	add(d.KB.FindSpec == nil, "KB.FindSpec")
	add(d.ContainerEnv == nil, "ContainerEnv")
	add(d.CollectEnv == nil, "CollectEnv")
	add(d.LoadConfig == nil, "LoadConfig")
	add(d.NowISO == nil, "NowISO")
	add(d.Monotonic == nil, "Monotonic")
	add(d.PID == nil, "PID")
	add(d.Version == "", "Version")
	add(d.Home == "", "Home")
	add(d.State == nil, "State")
	if len(missing) > 0 {
		panic("capabilities: BuildDeps 装配不全，缺：" + joinWith(missing, "、") +
			"（能力表这一层没有安全兜底：缺一项就是一份假结论）")
	}
	d.Host = d.Host.require()
	d.LLM = d.LLM.require()
	d.KB = d.KB.require()
	return d
}

type BuildOptions struct {
	Config     any
	Env        any
	Runner     Runner
	Toolchains any
	StartedAt  *string
	UseCache   *bool
	TTLSeconds *float64
}

func Build(deps BuildDeps, opts BuildOptions) *pyjson.Object {
	deps = deps.require()
	state := deps.State

	cfgValue := opts.Config
	if cfgValue == nil {
		cfgValue = safeConfig(deps.LoadConfig)
	}
	cfgValue = configAsDict(cfgValue)
	cfg := mapOf(cfgValue)

	run := opts.Runner
	if run == nil {
		run = deps.Runner
	}
	injectable := opts.Env != nil || opts.Runner != nil || opts.Toolchains != nil
	ttl := DefaultCapsTTLSeconds
	if opts.TTLSeconds != nil {
		ttl = *opts.TTLSeconds
	}
	useCache := true
	if opts.UseCache != nil {
		useCache = *opts.UseCache
	}
	key := CacheKey(cfgValue)

	if useCache && !injectable {
		if entry, ok := state.lookup(key); ok {
			if (deps.Monotonic() - entry.at) < ttl {
				cached := cloneObject(entry.caps)
				generated, present := cached.Get("generated_at")
				if !present {
					generated = ""
				}
				cached.Set("generated_at", generated)
				cached.Set("from_cache", true)
				return cached
			}
		}
	}

	envObj := opts.Env
	if envObj == nil {
		envObj = deps.CollectEnv()
	}
	osName := OSName(deps.Host, envObj)
	isWSL := IsWSL(deps.Host, envObj)
	container, composeOK := ContainerCaps(ContainerDeps{Runner: run, Environ: deps.Host.Environ})
	services := Services(deps.Host, envObj, osName)
	rows := ToolchainRows(cfg, opts.Toolchains, deps.Resolve)

	startedAt := state.startedAtOrSet(deps.NowISO)
	if opts.StartedAt != nil && *opts.StartedAt != "" { // `started_at or _STARTED_AT`
		startedAt = *opts.StartedAt
	}

	engine := pyjson.NewObjectFrom(
		pyjson.F("version", deps.Version),
		pyjson.F("pid", deps.PID()),
		pyjson.F("started_at", startedAt),
		pyjson.F("home", deps.Home),
		pyjson.F("api", "v1"),
	)
	host := Host(deps.Host, envObj, cfg)
	containerEnv := deps.ContainerEnv()
	forms := Forms(deps.Host, envObj, osName, isWSL, container, composeOK, services, rows)
	llm := LLM(deps.LLM, cfgValue, deps.Host.Environ)
	kb := KB(deps.KB, cfgValue)
	generatedAt := deps.NowISO()

	caps := pyjson.NewObjectFrom(
		pyjson.F("protocol", protocol.ProtocolVersion),
		pyjson.F("engine", engine),
		pyjson.F("host", host),
		pyjson.F("container", container),
		pyjson.F("container_env", containerEnv),
		pyjson.F("forms", forms),
		pyjson.F("services", services),
		pyjson.F("toolchains", rows),
		pyjson.F("llm", llm),
		pyjson.F("kb", kb),
		pyjson.F("generated_at", generatedAt),
		pyjson.F("cache_ttl_s", ttl),
		pyjson.F("from_cache", false),
	)
	caps.Set("capabilities_missing", Missing(caps))
	if useCache && !injectable && ttl > 0 {
		state.store(key, cacheEntry{at: deps.Monotonic(), caps: caps})
	}
	return caps
}

func CacheKey(cfg any) string {
	root := asTable(cfg)
	relevant := map[string]any{}
	for _, key := range cacheKeyFields {
		if value, found := root.lookupOK(key); found {
			relevant[key] = sortDeep(value)
		}
	}
	text, err := pyjson.Serialize(relevant)
	if err != nil {
		return cacheKeyRepr(root)
	}
	return text
}

func sortDeep(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		if item == nil {
			return nil
		}
		out := make(map[string]any, item.Len())
		for _, field := range item.Fields() {
			out[field.Key] = sortDeep(field.Value)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(item))
		for key, entry := range item {
			out[key] = sortDeep(entry)
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, sortDeep(entry))
		}
		return out
	case nil, bool, string, json.Number, float64, float32,
		int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return value
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		out := make([]any, 0, rv.Len())
		for index := 0; index < rv.Len(); index++ {
			out = append(out, sortDeep(rv.Index(index).Interface()))
		}
		return out
	case reflect.Map:
		out := map[string]any{}
		iter := rv.MapRange()
		for iter.Next() {
			out[pyStr(iter.Key().Interface())] = sortDeep(iter.Value().Interface())
		}
		return out
	}
	return pyStr(value) // `default=str`
}

func cacheKeyRepr(root table) string {
	parts := []string{}
	for _, key := range cacheKeyFields {
		if value, found := root.lookupOK(key); found {
			parts = append(parts, pytext.Repr(key)+": "+pyReprValue(value))
		}
	}
	return "{" + joinWith(parts, ", ") + "}"
}

func pyReprValue(value any) string {
	switch item := value.(type) {
	case *pyjson.Object:
		if item == nil {
			return "None"
		}
		parts := []string{}
		for _, field := range item.Fields() {
			parts = append(parts, pytext.Repr(field.Key)+": "+pyReprValue(field.Value))
		}
		return "{" + joinWith(parts, ", ") + "}"
	case map[string]any:
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := []string{}
		for _, key := range keys {
			parts = append(parts, pytext.Repr(key)+": "+pyReprValue(item[key]))
		}
		return "{" + joinWith(parts, ", ") + "}"
	case []any:
		parts := []string{}
		for _, entry := range item {
			parts = append(parts, pyReprValue(entry))
		}
		return "[" + joinWith(parts, ", ") + "]"
	case string:
		return pytext.Repr(item)
	case json.Number:
		if literal := pyjson.IntLiteral(item.String()); literal != nil {
			return literal.String()
		}
		if number, err := item.Float64(); err == nil {
			return pyjson.FormatFloat(number)
		}
		return item.String()
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	}
	return pyStr(value)
}

func safeConfig(load func() (any, error)) any {
	value, err := load()
	if err != nil {
		return map[string]any{}
	}
	return value
}

func configAsDict(value any) any {
	if _, ok := dictTable(value); ok {
		return value
	}
	return map[string]any{}
}

func mapOf(value any) map[string]any {
	switch item := value.(type) {
	case map[string]any:
		return item
	case *pyjson.Object:
		if item == nil {
			return map[string]any{}
		}
		out := make(map[string]any, item.Len())
		for _, field := range item.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return map[string]any{}
}

func cloneObject(obj *pyjson.Object) *pyjson.Object {
	if obj == nil {
		return pyjson.NewObject()
	}
	return pyjson.NewObjectFrom(obj.Fields()...)
}
