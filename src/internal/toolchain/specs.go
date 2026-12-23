package toolchain

import (
	"fmt"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/services"
)

// 工具链表（`services/toolchains.toml`）的加载与缓存 —— `load_specs` / `specs` / `get_spec`。
//
// **单一事实来源铁律**：表内容只改 `src/deployfix/services/toolchains.toml`；Go 侧读它的
// `//go:embed` 副本（`internal/services`，与 Python 侧**逐字节相同**、sha256 已经在 services 域
// 的金标里冻过）。这里**不**再把任何字段写第二遍。

// SpecsFileName 是那份表的文件名（`internal/services` 的嵌入资源键）。
//
// 它进金标（`constants.SPECS_FILE`）：把"Go 侧读的就是这一份"钉住，免得将来有人换了资源
// 却没人发现（表一空，整条 resolve 链就全塌成"没装"）。
const SpecsFileName = "toolchains.toml"

// Spec 是 `ToolchainSpec`（`@dataclass(frozen=True)`）的翻译 —— **字段名与声明顺序都照抄**，
// 因为 `Dump()` 的键序会进金标与界面。
type Spec struct {
	Key             string
	Title           string
	Version         string
	MinVersion      string
	Requires        []string
	Archive         string
	StripComponents int
	// Bin 的语义有两个：**显式写 `bin = ""`** 表示"可执行文件就在安装根"（Python embeddable
	// 就是这样）；**没写这个键**时才是默认 `"bin"`。所以这里不留 Go 零值歧义 —— 加载时已定。
	Bin            string
	Executable     string
	VersionRe      string
	Probe          []string
	SHA512         string
	URLs           []string
	ContainerImage string
	ContainerTool  string
	ContainerHome  string
	// VersionURLs 是"项目决定版本"的工具（JDK / Node / Go / Python）的多版本 URL 表：
	// `[]VersionURLs` 的**顺序 = TOML 文件里的声明顺序**（`supported_versions` 的输出顺序
	// 是用户可见的）。值里除了 urls 还可以有 archive —— 那是 v0.56.168 新增的：
	// 同一个版本的包在不同平台可能是不同格式（Windows .zip / Linux .tar.gz），
	// 一个 spec 只能写一种 archive，所以格式得能按版本+URL 单独说。
	// **它不进 `Dump()`**：`version_urls` 的序列化形状是金标冻着的跨语言契约。
	VersionURLs []VersionURLs
}

// VersionURLs 一个版本 → 该版本要下载的 URL 列表（+ 可选的归档类型覆盖）。
type VersionURLs struct {
	Version string
	URLs    []string
	// Archive 覆盖这一版这一批 URL 的归档类型（"zip" / "tar"；空 = 用 URL 后缀 / spec.Archive）。
	Archive string
}

// Dump 折成保序对象（键序 = dataclass 声明序）。
func (s *Spec) Dump() *pyjson.Object {
	versionURLs := []any{}
	for _, item := range s.VersionURLs {
		versionURLs = append(versionURLs, []any{item.Version, pyjson.AsList(item.URLs)})
	}
	return pyjson.NewObjectFrom(
		pyjson.F("key", s.Key),
		pyjson.F("title", s.Title),
		pyjson.F("version", s.Version),
		pyjson.F("min_version", s.MinVersion),
		pyjson.F("requires", pyjson.AsList(s.Requires)),
		pyjson.F("archive", s.Archive),
		pyjson.F("strip_components", s.StripComponents),
		pyjson.F("bin", s.Bin),
		pyjson.F("executable", s.Executable),
		pyjson.F("version_re", s.VersionRe),
		pyjson.F("probe", pyjson.AsList(s.Probe)),
		pyjson.F("sha512", s.SHA512),
		pyjson.F("urls", pyjson.AsList(s.URLs)),
		pyjson.F("container_image", s.ContainerImage),
		pyjson.F("container_tool", s.ContainerTool),
		pyjson.F("container_home", s.ContainerHome),
		pyjson.F("version_urls", versionURLs),
	)
}

// Specs 是整张表：`Keys` 的顺序 = **TOML 文件里的表顺序**（用户可见：`list_installed` /
// `toolchain_env` 都按它遍历，`supported_versions` 也按 spec 自己的顺序）。
type Specs struct {
	Keys  []string
	Items map[string]*Spec
}

// Get 取一条（缺 → `(nil, false)`）。
func (s Specs) Get(key string) (*Spec, bool) {
	spec, ok := s.Items[key]
	return spec, ok
}

// Len 表里有几条。
func (s Specs) Len() int { return len(s.Keys) }

// Dump 折成保序对象（键序 = 文件顺序；金标对账用）。
func (s Specs) Dump() *pyjson.Object {
	obj := pyjson.NewObject()
	for _, key := range s.Keys {
		obj.Set(key, s.Items[key].Dump())
	}
	return obj
}

// LoadSpecs 读工具链表（`load_specs`）：**每次真读**（不走缓存；缓存是 `SpecsState` 的事）。
//
// 读不出来 / 解析不了 → error（参考实现抛 `RuntimeError`，`_resolve_row` 会把它折成
// 「工具链解析失败（按不可用处理）：…」给用户看 —— 这里保留同一个形状）。
//
// **登记在案的差异**：参考实现的文案里带的是 `SPECS_FILE` 的**绝对路径**；Go 侧读的是嵌入资源，
// 没有那条路径，所以文案里给的是资源名。真机上到不了这条路（表坏了的话 `services` 域的金标先红）。
func LoadSpecs() (Specs, error) {
	out := Specs{Keys: []string{}, Items: map[string]*Spec{}}
	text, ok := services.Resources[SpecsFileName]
	if !ok {
		return out, fmt.Errorf("无法读取工具链表 %s: 嵌入资源不存在", SpecsFileName)
	}
	var raw map[string]any
	meta, err := toml.Decode(text, &raw)
	if err != nil {
		return out, fmt.Errorf("无法读取工具链表 %s: %w", SpecsFileName, err)
	}
	seen := map[string]bool{}
	for _, key := range meta.Keys() { // 顶层表：`{maven}` → `{maven, title}` → …（文件顺序）
		if len(key) != 1 || seen[key[0]] {
			continue
		}
		seen[key[0]] = true
		table, ok := raw[key[0]].(map[string]any)
		if !ok { // 非表的值：Python 的 `isinstance(raw, dict)` 过滤掉，这里一样
			continue
		}
		out.Keys = append(out.Keys, key[0])
		out.Items[key[0]] = specFromTable(key[0], table, raw, meta)
	}
	return out, nil
}

// specFromTable 把一条 TOML 表翻成一个 `Spec`（字段取值口径逐条照抄 `load_specs`）。
func specFromTable(key string, table map[string]any, raw map[string]any, meta toml.MetaData) *Spec {
	spec := &Spec{
		Key:             key,
		Title:           orStr(table["title"], key),
		Version:         orStr(table["version"], ""),
		MinVersion:      orStr(table["min_version"], ""),
		Requires:        strListOf(table["requires"]),
		Archive:         orStr(table["archive"], "tar.gz"),
		StripComponents: intOf(table["strip_components"]),
		Bin:             "bin", // 缺键时的默认；下面"键在就取 str(raw['bin'])"（显式空串要留住）
		Executable:      orStr(table["executable"], key),
		VersionRe:       orStr(table["version_re"], `(\S+)`),
		Probe:           strListOf(table["probe"]),
		SHA512:          orStr(table["sha512"], ""),
		URLs:            strListOf(table["urls"]),
		ContainerImage:  orStr(table["container_image"], ""),
		ContainerTool:   orStr(table["container_tool"], key),
		ContainerHome:   orStr(table["container_home"], "/tmp"),
		VersionURLs:     versionURLsOf(key, raw, meta),
	}
	if value, ok := table["bin"]; ok { // v0.56.39：`bin = ""` 是"就在安装根"，不是"缺键"
		spec.Bin = pyStr(value)
	}
	return spec
}

// versionURLsOf 取 `[<key>.versions.<ver>]` 各段的 urls，**按文件里的声明顺序**。
//
// 参考实现走的是 `(raw.get("versions") or {}).items()` —— Python 的 dict 保插入序，也就是
// TOML 文件顺序；Go 的 map 迭代是随机的，所以这里从 TOML 元数据里按文件顺序取
// （与 `capabilities.LoadBackends` 取顶层表顺序同一套办法）。
func versionURLsOf(key string, raw map[string]any, meta toml.MetaData) []VersionURLs {
	out := []VersionURLs{}
	versions, _ := raw[key].(map[string]any)["versions"].(map[string]any)
	if versions == nil {
		return out
	}
	seen := map[string]bool{}
	for _, parts := range meta.Keys() {
		if len(parts) < 3 || parts[0] != key || parts[1] != "versions" || seen[parts[2]] {
			continue
		}
		seen[parts[2]] = true
		body, ok := versions[parts[2]].(map[string]any)
		if !ok { // `if isinstance(body, dict)`：非表的段直接跳过
			continue
		}
		out = append(out, VersionURLs{
			Version: parts[2],
			URLs:    strListOf(body["urls"]),
			Archive: strings.ToLower(strings.TrimSpace(orStr(body["archive"], ""))),
		})
	}
	return out
}

// SupportedVersions 复刻 `supported_versions`：`[<key>.versions]` 声明了才算（顺序 = 声明序）。
func SupportedVersions(spec *Spec) []string {
	out := make([]string, 0, len(spec.VersionURLs))
	for _, item := range spec.VersionURLs {
		out = append(out, item.Version)
	}
	return out
}

// SpecsLoader 是"读一次表"的注入点（生产 = `LoadSpecs` 读嵌入资源）。
type SpecsLoader func() (Specs, error)

// SpecsState 是工具链表的**进程级缓存**（参考实现的模块级 `_SPECS`）。
//
// 参考实现的两个入口（`specs()` / `get_spec()`）都走"第一次读表、之后吃缓存"，所以
// "读了几次表"是契约的一部分（金标 `specs_lazy_twice_reads_once`）。
//
// 锁只护住缓存那一段（参考实现靠 GIL）；**不**护住调用方拿到表之后的用法。
type SpecsState struct {
	mu     sync.Mutex
	loader SpecsLoader
	cached *Specs
}

// NewSpecsState 造一个缓存（`loader` 为 nil → `LoadSpecs`）。
func NewSpecsState(loader SpecsLoader) *SpecsState {
	if loader == nil {
		loader = LoadSpecs
	}
	return &SpecsState{loader: loader}
}

// SystemSpecsState 是**引擎进程内**那一份（`_SPECS` 的等价物）。
func SystemSpecsState() *SpecsState { return systemSpecs }

var systemSpecs = NewSpecsState(LoadSpecs)

// Seed 预置一份表（= 参考实现里 `_SPECS` 已经被赋过值）。
//
// 用途有二：**测试/验收**注入合成表；以及"缓存短路"这条契约本身（金标 `specs_seeded_*`）。
func (s *SpecsState) Seed(specs Specs) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := specs
	s.cached = &copied
}

// Cached 如实回答"现在有没有缓存"（金标把 `_SPECS is not None` 记进结果）。
func (s *SpecsState) Cached() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cached != nil
}

// Specs 复刻 `specs()`：懒加载 + 缓存（第二次起**不再读表**）。
func (s *SpecsState) Specs() (Specs, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached == nil {
		loaded, err := s.loader()
		if err != nil {
			return Specs{Keys: []string{}, Items: map[string]*Spec{}}, err
		}
		s.cached = &loaded
	}
	return *s.cached, nil
}

// Get 复刻 `get_spec(key)`：`None` → `(nil, nil)`（**不是** error —— 表本身没问题）。
func (s *SpecsState) Get(key string) (*Spec, error) {
	specs, err := s.Specs()
	if err != nil {
		return nil, err
	}
	spec, _ := specs.Get(key)
	return spec, nil
}
