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

// 整张能力表 + TTL 缓存 —— `src/deployfix/capabilities.py` 的第五批（后半）：
// `_cache_key` / `_CAPS_CACHE` / `invalidate_cache` / `build_capabilities`。
//
// `Build` 把前四批的探测面（容器后端 / 宿主与 Shell / 工具链 / LLM / KB）**拼成一张表** ——
// 这张表的形状与键序就是 `/api/v1/capabilities` 的响应体候选：
//
//	protocol / engine{version,pid,started_at,home,api} / host / container / container_env /
//	forms / services / toolchains / llm / kb / generated_at / cache_ttl_s / from_cache
//	+ 末尾追加的 capabilities_missing
//
// **TTL 缓存只在"真实环境"路径上生效**（参考实现的 `injectable`）：`env` / `runner` /
// `toolchains` 三个入参**只要有一个被注入就一律现算**，因为单测里换了假 Runner 却读到真环境
// 的缓存会错得莫名其妙。缓存键 = `CacheKey(cfg)`（只包含影响结论的那几个配置段）。
//
// **装配纪律（§10.4 第 43 条）**：`BuildDeps` 的每一个注入点都是必填 —— 少接一个都会给出
// "看着像成功"的假结论（没有 Runner → 容器形态恒 false、没有 CollectEnv → 指纹恒空、
// 没有 ContainerEnv → 容器环境恒缺失、没有 State → 缓存静默失效）。缺哪个就 panic 点名哪个。

// DefaultCapsTTLSeconds 能力表缓存的默认 TTL（`_DEFAULT_CAPS_TTL_S`，逐字）。
const DefaultCapsTTLSeconds = 30.0

// cacheKeyFields 是"影响结论"的配置段（`_cache_key` 的键序，随后按键排序序列化）。
var cacheKeyFields = []string{"kb", "toolchain", "llm", "sandbox", "mirror"}

// cacheEntry 一条缓存：写入时的单调时钟读数 + 那份能力表（TTL 比较用它）。
type cacheEntry struct {
	at   float64
	caps *pyjson.Object
}

// BuildState 是"引擎进程内"的能力表状态（参考实现的两个模块级全局：`_CAPS_CACHE` 与
// `_STARTED_AT`）。
//
// 与参考实现的一处**实现层差异（登记在案）**：Go 的 map 不是并发安全的（参考实现靠 GIL），
// 所以这里加了互斥锁；锁只护住缓存读写与 `startedAt`，**不护住探测本身**（两个 goroutine
// 同时重探偶尔会各写一次，与参考实现的语义一致）。
type BuildState struct {
	mu        sync.Mutex
	cache     map[string]cacheEntry
	startedAt *string
}

// NewBuildState 建一份空状态（= 参考实现模块导入时的两个全局）。
func NewBuildState() *BuildState {
	return &BuildState{cache: map[string]cacheEntry{}}
}

// Invalidate 清空能力缓存（`invalidate_cache`：装了新容器后端 / 改了配置 / 引擎重启后调用）。
//
// 注意它**不**动 `startedAt`（参考实现也只 clear `_CAPS_CACHE`）。
func (s *BuildState) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cache = map[string]cacheEntry{}
}

// SetStartedAt 预置"进程内首次调用时间"（`_STARTED_AT` 的等价物）：引擎可以在启动时显式
// 写一次，测试用它注入固定值。不写时由第一次 `Build` 惰性赋值。
func (s *BuildState) SetStartedAt(value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startedAt = &value
}

// StartedAt 读当下的"进程内首次调用时间"（没写过 → 空串 + false）。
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

// startedAtOrSet 复刻 `if _STARTED_AT is None: _STARTED_AT = _now_iso()`：
// **已经写过就不再读时钟**（金标 `caps_started_at_global_reused` 的 calls 只有一次 `now_iso`）。
func (s *BuildState) startedAtOrSet(now func() string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.startedAt == nil {
		value := now()
		s.startedAt = &value
	}
	return *s.startedAt
}

// BuildDeps 是整张能力表的注入点：前四批的探测面 + 六个"整张表"才需要的部件。
//
// `Environ` **只有一份**（就在 `Host.Environ` 里，Python 侧是同一个 `os.environ`）——
// 容器探测、WSL 判定、shell、elevation、LLM 的 `key_env`/占位符回落全都读它，
// 所以不另设一个会跟它跑偏的字段。nil = 空环境，**绝不回落到真 `os.environ`**。
type BuildDeps struct {
	// 前四批的五个探测面（逐个都用各自的 require() 兜底）。
	Runner  Runner
	Host    HostDeps
	Resolve Resolver
	LLM     LLMDeps
	KB      KBDeps

	// ContainerEnv 是 `_container_env_dict()` 的注入点（容器环境就绪度）。
	// **真实现会真跑容器探测**（`containerenv.Probe`），能力表这一层只把它当"读机器"的一种。
	ContainerEnv func() any
	// CollectEnv 是 `env=None` 时的环境指纹注入点（`env/fingerprint.py::collect_env`）。
	CollectEnv func() any
	// LoadConfig 是 `config=None` 时的用户配置注入点（`config.load_config`）；
	// 返回 error = 参考实现 `_safe_config()` 吞掉的那几类失败 → 降级成空配置。
	LoadConfig func() (any, error)

	// 自身状态：都会进能力表，所以必须能注入（§10.4 第 46 条：钉真值会让金标跟着 bump 一起红）。
	NowISO    func() string
	Monotonic func() float64
	PID       func() int
	Version   string
	Home      string

	// State 是缓存 + 首次调用时间（`_CAPS_CACHE` / `_STARTED_AT`）。
	State *BuildState
}

// require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名（§10.4 第 43 条）。
//
// 注意这里**逐项写 `== nil`**，不能把它们装进 `any` 再判空：Go 里"值为 nil 的函数"装箱成
// 接口后**不等于 nil**（类型有了），那样整张清单会静默失效 —— 装配守卫单测第一版就是这么红的。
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
	// 子探测面各自的口径再跑一遍（单点维护，免得两处清单漂移）。
	d.Host = d.Host.require()
	d.LLM = d.LLM.require()
	d.KB = d.KB.require()
	return d
}

// BuildOptions 对应 `build_capabilities` 的关键字入参。
//
// 指针字段是为了区分"没给"与"给了零值"（Go 零值 ≠ Python 默认值，§10.4 第 12/22 条）：
// `UseCache` nil → 默认 true；`TTLSeconds` nil → 默认 30.0；`StartedAt` nil → 用全局值。
type BuildOptions struct {
	Config     any
	Env        any
	Runner     Runner
	Toolchains any
	StartedAt  *string
	UseCache   *bool
	TTLSeconds *float64
}

// Build 产出 capabilities v1（`build_capabilities`）。
//
// 全程只读：不联网（除注入的本地 Ollama 探测）、不安装、不写文件、不抛异常 ——
// 所有失败都降级成"没有"（探针炸掉 → 那一条按不可用；配置读不出来 → 空配置）。
func Build(deps BuildDeps, opts BuildOptions) *pyjson.Object {
	deps = deps.require()
	state := deps.State

	cfgValue := opts.Config
	if cfgValue == nil {
		cfgValue = safeConfig(deps.LoadConfig)
	}
	// 登记在案的小差异：参考实现只在"显式传 config"那一支上做 `isinstance(x, dict)` 检查，
	// `_safe_config()` 那一支直接信 load_config 的返回；两支都归一成 dict 更安全，而
	// load_config 本来就只返回 dict。
	cfgValue = configAsDict(cfgValue)
	cfg := mapOf(cfgValue)

	run := opts.Runner
	if run == nil {
		run = deps.Runner
	}
	// **只在真实环境路径上缓存**：三个入参有一个被注入就现算（参考实现的原始理由见模块头）。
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
			// 严格小于：`(now - at) < ttl`（等于 TTL 的那一刻已经过期，金标
			// `cache_script_ttl_boundary_is_strict` 钉住）。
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

	// 取值顺序是契约（金标记录每一次"读机器"，按发生顺序）：
	// os_name → is_wsl → 容器 → 服务 → 工具链 → 首次调用时间 → 建表
	// （host → container_env → forms → llm → kb → generated_at）。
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
	caps.Set("capabilities_missing", Missing(caps)) // 末尾追加（参考实现是建完表再补这一段）
	if useCache && !injectable && ttl > 0 {
		state.store(key, cacheEntry{at: deps.Monotonic(), caps: caps})
	}
	return caps
}

// CacheKey 缓存键（`_cache_key`）：只取"影响结论"的配置段，**按键排序**、`ensure_ascii=False`
// 序列化 —— 于是"配置里的键序"不影响命中，而"改过 kb/toolchain/llm/sandbox/mirror"一定换键。
//
// 文本本身进金标（`cache` 组 7 例），因为它决定了"什么算同一份配置"；`*pyjson.Object` 会先
// 按 Python 的 `sort_keys=True` 递归展开成普通 map（`sortDeep`），普通 map 由 `Serialize` 排序。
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
		// 参考实现的兜底是 `except (TypeError, ValueError): return repr(relevant)`。
		// `sortDeep` 已经把未知标量按 `default=str` 折成文本，所以这一支实际到不了
		// （登记在案；`build_internal_test.go` 单独盖住 repr 那一半）。
		return cacheKeyRepr(root)
	}
	return text
}

// sortDeep 复刻 `json.dumps(..., sort_keys=True, default=str)` 的输入规整：
// `*pyjson.Object` → 普通 map（递归），切片 / map（含 TOML 解出来的 `[]map[string]any`）递归，
// 其余标量原样交给 `pyjson.Serialize`，不认识的类型按 `str()` 折成文本。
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

// cacheKeyRepr 复刻 `repr(relevant)`：键序 = `_cache_key` 里那个字典推导式的字段顺序。
func cacheKeyRepr(root table) string {
	parts := []string{}
	for _, key := range cacheKeyFields {
		if value, found := root.lookupOK(key); found {
			parts = append(parts, pytext.Repr(key)+": "+pyReprValue(value))
		}
	}
	return "{" + joinWith(parts, ", ") + "}"
}

// pyReprValue 是 Python `repr()` 在本包会用到的形态上的翻译（dict / list / 标量）。
//
// 普通 `map[string]any` 在 Go 里没有插入序，按键排序以保证确定性（登记的差异：
// Python 的 repr 保插入序）—— 这一支实际到不了（见 `CacheKey`）。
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

// safeConfig 复刻 `_safe_config()`：读用户配置，失败降级成空配置（能力上报优先于精度）。
//
// **登记在案的有意差异**：参考实现只吞 `(ConfigError, OSError, ValueError, RuntimeError)`，
// Go 侧吞**任何** error（与 `Resolver` / `KBCounter` 同一条）。
func safeConfig(load func() (any, error)) any {
	value, err := load()
	if err != nil {
		return map[string]any{}
	}
	return value
}

// configAsDict 复刻 `config if isinstance(config, dict) else {}`（`*pyjson.Object` 算 dict）。
func configAsDict(value any) any {
	if _, ok := dictTable(value); ok {
		return value
	}
	return map[string]any{}
}

// mapOf 把配置折成 `map[string]any`（`Host` / `ToolchainRows` 要的就是它）：
// 只做**顶层**转换，嵌套值原样带过去（下游各自用 `asTable` / `dictTable` 认两种形态）。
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

// cloneObject 浅拷贝一份保序对象（参考实现的 `dict(hit[1])`）：缓存命中时改 `from_cache`
// **不能**改到存起来的那一份。
func cloneObject(obj *pyjson.Object) *pyjson.Object {
	if obj == nil {
		return pyjson.NewObject()
	}
	return pyjson.NewObjectFrom(obj.Fields()...)
}
