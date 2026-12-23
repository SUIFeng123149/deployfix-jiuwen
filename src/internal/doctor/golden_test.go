package doctor_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/doctor"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
)

// `doctor` 金标重放（P4 第九块 · C 轨）。
//
// 冻的是【逐 provider 结论的**行序与三种 detail 形状** + `ms` 的截断口径 +
// Ollama 前置检查的"不发 chat" + 两档异常文案 + embedding 四档 +
// `calls`（发出去的 messages / temperature / timeout / retries / 时钟值 / 目录清单）】。
//
// **注入面与 regen.py 一一对应**：假 provider 链、假网关（构造与 chat 各记一条）、
// 假时钟、假 environ/home、假目录清单、假 `Path`（`is_dir`/`iterdir` 进 `calls`）。
// 假 `IsOllamaProvider` **转调真实现**（判定只有一份）。
// `GateEnv` 一律"全开"—— 金标重放走的是**注入的假件**，生产闸门由 `assembly_test.go`
// 的哨兵单测单独钉（别在金标里验闸门）。
func TestGoldenDoctor(t *testing.T) {
	const wantCases = 31

	cases, expected, err := golden.Load("doctor")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceDoctorHome(cases)
	allowed, err := golden.LoadAllowed("doctor")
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
		got := runDoctorCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenDoctor(wantCanon, 1600), shortenDoctor(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenDoctor(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位（与 checker 域同一手法）────────
func replaceDoctorHome(cases *pyjson.Object) *pyjson.Object {
	return replaceDoctorObject(cases, 0)
}

func replaceDoctorText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceDoctorObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceDoctorText(field.Key), replaceDoctorAny(field.Value, depth+1))
	}
	return out
}

func replaceDoctorAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceDoctorText(typed)
	case *pyjson.Object:
		return replaceDoctorObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceDoctorAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 假件（照抄 regen.py 的注入面）───────────────────────────────────────────
type doctorFake struct {
	calls       []any
	providers   []*pyjson.Object
	providerErr string
	ollama      map[string]string
	chat        map[string]*pyjson.Object
	monotonic   []float64
	monoAt      int
	environ     map[string]string
	home        string
	dirs        map[string]bool
	listing     map[string][]string
	config      map[string]any
}

func (f *doctorFake) record(key string, value any) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(key, value)))
}

func (f *doctorFake) callsOrEmpty() []any {
	if f.calls == nil {
		return []any{}
	}
	return f.calls
}

func (f *doctorFake) providersFromConfig(config map[string]any) ([]llm.ProviderConfig, error) {
	f.record("providers_from_config", config)
	if f.providerErr != "" {
		return nil, errors.New(f.providerErr)
	}
	out := []llm.ProviderConfig{}
	for _, row := range f.providers {
		out = append(out, providerOf(row))
	}
	return out, nil
}

func (f *doctorFake) isOllama(provider llm.ProviderConfig) bool {
	f.record("is_ollama_provider", []any{provider.Name, provider.BaseURL})
	// 判定**转调真实现**（这一层不重造第二份子串规则）。
	return llm.IsOllamaProvider(provider)
}

func (f *doctorFake) ollamaStatus(provider llm.ProviderConfig) (string, error) {
	f.record("ollama_model_status", []any{provider.Name, provider.BaseURL})
	return f.ollama[provider.Name], nil
}

func (f *doctorFake) newProvider(provider llm.ProviderConfig, timeoutSeconds float64,
	retriesPerProvider int) (doctor.Provider, error) {
	f.record("gateway", []any{providerBrief(provider), timeoutSeconds, retriesPerProvider})
	return fakeProvider{fake: f, name: provider.Name}, nil
}

func (f *doctorFake) now() float64 {
	var value float64
	if f.monoAt < len(f.monotonic) {
		value = f.monotonic[f.monoAt]
	}
	f.monoAt++
	f.record("monotonic", value)
	return value
}

func (f *doctorFake) isDir(path string) bool {
	f.record("is_dir", path)
	return f.dirs[path]
}

func (f *doctorFake) listDir(path string) []string {
	f.record("iterdir", path)
	return f.listing[path]
}

func (f *doctorFake) modelCacheDir() string {
	f.record("model_cache_dir", true)
	// 假件按**参考实现那条规则**给值（`rag/store.py::model_cache_dir`）：
	// 环境变量优先、否则 `home/deployfix-data/models`。**生产那一份规则的覆盖**
	// 靠 `assembly_test.go` 的 `TestProductionModelCacheDirFollowsReference`（真 setenv）。
	if value := f.environ[doctor.EmbedCacheEnv]; value != "" {
		return value
	}
	return hostpath.Concat(hostpath.Concat(f.home, doctor.EmbedCacheHome), doctor.EmbedCacheLeaf)
}

func (f *doctorFake) deps() doctor.Deps {
	return doctor.Deps{
		ProvidersFromConfig: f.providersFromConfig,
		IsOllamaProvider:    f.isOllama,
		OllamaStatus:        f.ollamaStatus,
		NewProvider:         f.newProvider,
		Now:                 f.now,
		ModelCacheDir:       f.modelCacheDir,
		IsDir:               f.isDir,
		ListDir:             f.listDir,
		LoadConfig:          func() (map[string]any, error) { return f.config, nil },
		ListInstalled:       func(map[string]any) ([]any, error) { return []any{}, nil },
		ToolsDir:            func(map[string]any) string { return "" },
		SpecByKey:           func(string) *toolchain.Spec { return nil },
		GateEnv:             func(string) string { return "" },
	}
}

// fakeProvider 是假网关（`Chat` 记一条 `chat`，然后按用例声明的形状返回/抛错）。
type fakeProvider struct {
	fake *doctorFake
	name string
}

func (p fakeProvider) Chat(messages []any, temperature int) (string, error) {
	p.fake.record("chat", []any{messages, temperature})
	plan := p.fake.chat[p.name]
	if plan == nil {
		return "", nil
	}
	if spec := golden.Obj(golden.Value(plan, "error")); spec != nil {
		message := golden.Str(spec, "message")
		if golden.Str(spec, "kind") == "llm" {
			return "", &llm.Error{Message: message}
		}
		return "", fakeError{typeName: golden.Str(spec, "type"), message: message}
	}
	return golden.Str(plan, "reply"), nil
}

// fakeError 让假异常也能给出 Python 的 `type(exc).__name__`。
type fakeError struct {
	typeName string
	message  string
}

func (e fakeError) Error() string { return e.message }

func (e fakeError) PyTypeName() string { return e.typeName }

func providerOf(row *pyjson.Object) llm.ProviderConfig {
	return llm.ProviderConfig{
		Name:     golden.Str(row, "name"),
		BaseURL:  golden.Str(row, "base_url"),
		Model:    golden.Str(row, "model"),
		APIKey:   golden.Str(row, "api_key"),
		Priority: int(golden.Int(row, "priority")),
	}
}

// providerBrief 摘要 —— **没有 `api_key`**（与 regen 侧的 provider_brief 逐字同形）。
func providerBrief(provider llm.ProviderConfig) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("name", provider.Name), pyjson.F("base_url", provider.BaseURL),
		pyjson.F("model", provider.Model), pyjson.F("priority", provider.Priority))
}

func newDoctorFake(c *pyjson.Object) *doctorFake {
	fake := &doctorFake{
		ollama:    map[string]string{},
		chat:      map[string]*pyjson.Object{},
		environ:   map[string]string{},
		dirs:      map[string]bool{},
		listing:   map[string][]string{},
		home:      "/home/tester",
		monotonic: []float64{},
	}
	for _, raw := range golden.Arr(c, "providers") {
		fake.providers = append(fake.providers, golden.Obj(raw))
	}
	fake.providerErr = golden.Str(c, "providers_error")
	if table := golden.Obj(golden.Value(c, "ollama_status")); table != nil {
		for _, field := range table.Fields() {
			fake.ollama[field.Key] = pyTextValue(field.Value)
		}
	}
	if table := golden.Obj(golden.Value(c, "chat")); table != nil {
		for _, field := range table.Fields() {
			fake.chat[field.Key] = golden.Obj(field.Value)
		}
	}
	for _, raw := range golden.Arr(c, "monotonic") {
		fake.monotonic = append(fake.monotonic, floatValue(raw))
	}
	if table := golden.Obj(golden.Value(c, "environ")); table != nil {
		for _, field := range table.Fields() {
			fake.environ[field.Key] = pyTextValue(field.Value)
		}
	}
	if golden.Has(c, "home") {
		fake.home = golden.Str(c, "home")
	}
	for _, raw := range golden.Arr(c, "fs_dirs") {
		fake.dirs[pyTextValue(raw)] = true
	}
	if table := golden.Obj(golden.Value(c, "listing")); table != nil {
		for _, field := range table.Fields() {
			names := []string{}
			if items, ok := field.Value.([]any); ok {
				for _, item := range items {
					names = append(names, pyTextValue(item))
				}
			}
			fake.listing[field.Key] = names
		}
	}
	if config := golden.Obj(golden.Value(c, "config")); config != nil {
		fake.config = objectToMap(config)
	} else {
		fake.config = map[string]any{}
	}
	return fake
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────
func runDoctorCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake := newDoctorFake(c)
	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "constants":
		result = doctor.Constants()
	case "run":
		timeout := doctor.DefaultTimeout
		if golden.Has(c, "timeout_s") {
			timeout = floatValue(golden.Value(c, "timeout_s"))
		}
		rows, err := doctor.Run(fake.deps(), fake.config, timeout)
		if err != nil {
			// 参考实现在这条路上一路冒泡（金标掩码成 `<EXC>`）—— Go 侧同样如实回错。
			result = pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
		} else {
			result = doctor.RowsToAny(rows)
		}
	case "any_ok":
		rows := []doctor.Row{}
		for _, raw := range golden.Arr(c, "rows") {
			row := golden.Obj(raw)
			rows = append(rows, doctor.Row{OK: boolValue(golden.Value(row, "ok"))})
		}
		result = doctor.AnyOK(rows)
	case "embedding":
		result = doctor.EmbeddingStatus(fake.deps(), fake.config)
	default:
		t.Fatalf("未知 fn：%s", fn)
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", fake.callsOrEmpty()))
}

// ── 取值小工具 ──────────────────────────────────────────────────────────────
func pyTextValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func floatValue(value any) float64 {
	switch item := value.(type) {
	case float64:
		return item
	case int64:
		return float64(item)
	case int:
		return float64(item)
	}
	if number, ok := value.(interface{ String() string }); ok {
		if parsed, err := strconv.ParseFloat(number.String(), 64); err == nil {
			return parsed
		}
	}
	return 0
}

func boolValue(value any) bool {
	if flag, ok := value.(bool); ok {
		return flag
	}
	if value == nil {
		return false
	}
	if number, ok := value.(interface{ String() string }); ok {
		return number.String() != "" && number.String() != "0"
	}
	return false
}

func objectToMap(object *pyjson.Object) map[string]any {
	out := map[string]any{}
	for _, field := range object.Fields() {
		out[field.Key] = objectValue(field.Value)
	}
	return out
}

func objectValue(value any) any {
	switch typed := value.(type) {
	case *pyjson.Object:
		return objectToMap(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, objectValue(item))
		}
		return out
	}
	return value
}
