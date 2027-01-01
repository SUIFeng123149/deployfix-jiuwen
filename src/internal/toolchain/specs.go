package toolchain

import (
	"fmt"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/services"
)

const SpecsFileName = "toolchains.toml"

type Spec struct {
	Key             string
	Title           string
	Version         string
	MinVersion      string
	Requires        []string
	Archive         string
	StripComponents int
	Bin             string
	Executable      string
	VersionRe       string
	Probe           []string
	SHA512          string
	URLs            []string
	ContainerImage  string
	ContainerTool   string
	ContainerHome   string
	VersionURLs     []VersionURLs
}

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

type Specs struct {
	Keys  []string
	Items map[string]*Spec
}

func (s Specs) Get(key string) (*Spec, bool) {
	spec, ok := s.Items[key]
	return spec, ok
}

// Len 表里有几条。
func (s Specs) Len() int { return len(s.Keys) }

func (s Specs) Dump() *pyjson.Object {
	obj := pyjson.NewObject()
	for _, key := range s.Keys {
		obj.Set(key, s.Items[key].Dump())
	}
	return obj
}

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
	for _, key := range meta.Keys() {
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
	if value, ok := table["bin"]; ok {
		spec.Bin = pyStr(value)
	}
	return spec
}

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

func SupportedVersions(spec *Spec) []string {
	out := make([]string, 0, len(spec.VersionURLs))
	for _, item := range spec.VersionURLs {
		out = append(out, item.Version)
	}
	return out
}

// SpecsLoader 是"读一次表"的注入点（生产 = `LoadSpecs` 读嵌入资源）。
type SpecsLoader func() (Specs, error)

type SpecsState struct {
	mu     sync.Mutex
	loader SpecsLoader
	cached *Specs
}

func NewSpecsState(loader SpecsLoader) *SpecsState {
	if loader == nil {
		loader = LoadSpecs
	}
	return &SpecsState{loader: loader}
}

func SystemSpecsState() *SpecsState { return systemSpecs }

var systemSpecs = NewSpecsState(LoadSpecs)

func (s *SpecsState) Seed(specs Specs) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := specs
	s.cached = &copied
}

func (s *SpecsState) Cached() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cached != nil
}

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

func (s *SpecsState) Get(key string) (*Spec, error) {
	specs, err := s.Specs()
	if err != nil {
		return nil, err
	}
	spec, _ := specs.Get(key)
	return spec, nil
}
