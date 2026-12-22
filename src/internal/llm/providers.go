package llm

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// ProviderConfig 是 provider 链里的一行（对应参考实现的 pydantic `ProviderConfig`）。
//
// 字段与默认值逐字照抄：`name="api"` / `base_url=""` / `model=""` / `api_key=""` /
// `priority=1`。**`api_key` 永不进金标、永不进日志**（铁律 6）——
// `/api/v1/llm` 只回掩码，`Status` 只回 `has_key`。
type ProviderConfig struct {
	Name     string
	BaseURL  string
	Model    string
	APIKey   string
	Priority int
}

// 两条"配置坏了"的 error（参考实现抛 CPython 的 AttributeError，见
// `testdata/golden/llm/allowed_differences.json`：Go 侧如实点名，判据一致 —— 都是失败）。
var (
	// ErrLLMSectionNotTable `[llm]` 段不是表。
	ErrLLMSectionNotTable = errors.New("[llm] 段不是表（参考实现会抛 AttributeError；请检查 config.toml）")
	// ErrProviderRowNotTable `[[llm.providers]]` 里有一行不是表。
	ErrProviderRowNotTable = errors.New("llm.providers 里有一行不是表（请检查 config.toml 的 [[llm.providers]] 块）")
	// ErrProviderRowsNotList `llm.providers` 不是表数组。
	ErrProviderRowsNotList = errors.New("llm.providers 不是表数组（应当是一串 [[llm.providers]] 块）")
)

// ProvidersFromConfig 复刻 `_providers_from_config(cfg)`：取出 provider 链并按
// `priority` **稳定**排序；**没有 `model` 的行被丢掉**。
//
// `cfg == nil` 对应参考实现的 `cfg = cfg or load_config()`（走注入的 `LoadConfig`）。
// 传一个**空但非 nil** 的 map 也走同一条路（Python 里 `{}` 是假值）。
func (d Deps) ProvidersFromConfig(cfg map[string]any) ([]ProviderConfig, error) {
	if len(cfg) == 0 {
		loaded, err := d.LoadConfig()
		if err != nil {
			return nil, err
		}
		cfg = loaded
	}
	section, err := mapField(cfg, "llm", ErrLLMSectionNotTable)
	if err != nil {
		return nil, err
	}
	raw, has := section["providers"]
	if !has || !truthy(raw) {
		return nil, nil
	}
	rows, ok := listOf(raw)
	if !ok {
		// 参考实现会去迭代它（字符串按字符、dict 按键），而每一项都要过 `p.get("model")`
		// —— 于是**必然**抛 AttributeError（只有空串那种假值才落到 `or []`）。
		// Go 侧同样返回失败（见 `testdata/golden/llm/allowed_differences.json`），
		// 绝不静默返回一条空 provider 链（那会让"配置坏了"看起来像"没配"）。
		return nil, ErrProviderRowsNotList
	}
	providers := []ProviderConfig{}
	for _, item := range rows {
		row, ok := mapOf(item)
		if !ok {
			return nil, ErrProviderRowNotTable
		}
		if !truthy(row["model"]) {
			continue
		}
		priority := 1
		if value, has := row["priority"]; has && value != nil {
			parsed, ok := intValue(value)
			if !ok {
				return nil, errors.New("llm.providers.priority 不是整数：" + pyStr(value))
			}
			priority = parsed
		}
		providers = append(providers, ProviderConfig{
			Name:     strField(row, "name", "api"),
			BaseURL:  strField(row, "base_url", ""),
			Model:    strField(row, "model", ""),
			APIKey:   strField(row, "api_key", ""),
			Priority: priority,
		})
	}
	// `sorted(..., key=lambda p: p.priority)` 是**稳定**排序（同 priority 保持原顺序）。
	sort.SliceStable(providers, func(i, j int) bool {
		return providers[i].Priority < providers[j].Priority
	})
	return providers, nil
}

// ForConfigOptions 是 `gateway_for_config` 的关键字参数。
type ForConfigOptions struct {
	// RetriesPerProvider 同一 provider 内的重试次数（**默认 1**，与 `LLMGateway()` 的 3 不同）。
	RetriesPerProvider *int
	// Timeout 显式超时（秒）；nil = 取 `[llm].timeout_s`。
	Timeout *float64
	// Transport 参考实现里那个 `httpx.BaseTransport` 注入点。
	//
	// **登记在案的差异**：Go 侧把整个出网原语（`HTTP`）都换成了注入点，于是
	// `transport` 没有对位的接缝 —— 这里照样接住它（不报错、不影响行为），
	// 只为让"传了 transport 的调用方"保持同样的成功路径。
	Transport any
}

// ForConfig 复刻 `gateway_for_config(cfg, retries_per_provider=1, timeout=None, transport=None)`。
//
// 三条判据逐字照抄：① 超时取自 `cfg["llm"]["timeout_s"]`（缺省 240s；非数字/0/null 一律回落）；
// ② **传入的配置里 provider 链为空时，回到默认配置文件再读一次**
// （`if not providers and cfg is not None`）—— 否则"配置对象不全 → 入口静默降级"很难查；
// ③ `cfg == nil`（Python 的 `None`）**不做**这次回落（它本来就只读默认配置）。
func (d Deps) ForConfig(cfg map[string]any, opts ForConfigOptions) (*Gateway, error) {
	given := cfg != nil
	if !given {
		cfg = map[string]any{}
	}
	section, _ := mapField(cfg, "llm", ErrLLMSectionNotTable)
	timeout := DefaultTimeout
	if opts.Timeout != nil {
		timeout = *opts.Timeout
	} else if value, has := section["timeout_s"]; has && truthy(value) {
		if parsed, ok := floatValue(value); ok {
			timeout = parsed
		}
	}
	providers, err := d.ProvidersFromConfig(cfg)
	if err != nil {
		return nil, err
	}
	if len(providers) == 0 && given {
		providers, err = d.ProvidersFromConfig(nil)
		if err != nil {
			return nil, err
		}
	}
	retries := GatewayForConfigRetries
	if opts.RetriesPerProvider != nil {
		retries = *opts.RetriesPerProvider
	}
	return NewGateway(d, providers, timeout, retries), nil
}

// IsOllamaProvider 复刻 `is_ollama_provider`：默认端口 11434 / 本地地址 / 名称含 ollama。
//
// 判据是 `base_url.lower()` 里的**子串**（不是解析 URL）—— 照抄（`is_ollama_provider` 的
// `11434` 出现在路径里也算命中，金标 `port_anywhere_in_url` 钉住了）。
func IsOllamaProvider(provider ProviderConfig) bool {
	host := strings.ToLower(provider.BaseURL)
	return strings.Contains(host, "11434") || strings.Contains(host, "ollama") ||
		strings.Contains(host, "localhost") || strings.Contains(host, "127.0.0.1")
}

// ── Python 值语义小工具 ─────────────────────────────────────────────────────

// mapField 取一个"必须是映射"的段（缺失/假值 → 空表；真值但不是映射 → err）。
func mapField(source map[string]any, key string, err error) (map[string]any, error) {
	value, has := source[key]
	if !has || !truthy(value) {
		return map[string]any{}, nil
	}
	section, ok := mapOf(value)
	if !ok {
		return nil, err
	}
	return section, nil
}

// mapOf 认两种"映射"：`*pyjson.Object`（JSON 解出来的保序对象）与 `map[string]any`（TOML）。
func mapOf(value any) (map[string]any, bool) {
	switch item := value.(type) {
	case map[string]any:
		return item, true
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = field.Value
		}
		return out, true
	}
	return nil, false
}

// listOf 认三种"切片"（§10.4 第 92 条：TOML 的 `[[params]]` 是 `[]map[string]any`）：
// `[]any`（JSON）/ `[]map[string]any`（TOML 的数组表）/ `[]string`。
func listOf(value any) ([]any, bool) {
	switch item := value.(type) {
	case []any:
		return item, true
	case []map[string]any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out, true
	case []string:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out, true
	}
	return nil, false
}

// truthy 复刻 `if v` 的真值判定（空表/空串/0/None/false 都是假）。
func truthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		number, err := strconv.ParseFloat(item.String(), 64)
		return err == nil && number != 0
	case float64:
		return item != 0
	case int:
		return item != 0
	case int64:
		return item != 0
	case []any:
		return len(item) > 0
	case []map[string]any:
		return len(item) > 0
	case []string:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item.Len() > 0
	}
	return true
}

// strField 取一个字符串字段：**只认字符串**；缺失/非字符串走默认值
// （参考实现靠 pydantic 的 `str` 校验，非字符串会抛 ValidationError —— 真配置里不会出现）。
func strField(source map[string]any, key, fallback string) string {
	value, has := source[key]
	if !has || value == nil {
		return fallback
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fallback
}

// intValue 把 JSON/TOML 里的整数认出来（含 pydantic 的 `"2"` → `2` 宽松强转）。
func intValue(value any) (int, bool) {
	switch item := value.(type) {
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number), true
		}
		if number, err := item.Float64(); err == nil && number == float64(int(number)) {
			return int(number), true
		}
	case int:
		return item, true
	case int64:
		return int(item), true
	case float64:
		if item == float64(int(item)) {
			return int(item), true
		}
	case string:
		if number, err := strconv.Atoi(strings.TrimSpace(item)); err == nil {
			return number, true
		}
	}
	return 0, false
}

// floatValue 把 JSON/TOML 里的数字认出来（含 `"30"` → `30.0`）。
func floatValue(value any) (float64, bool) {
	switch item := value.(type) {
	case json.Number:
		if number, err := item.Float64(); err == nil {
			return number, true
		}
	case float64:
		return item, true
	case int:
		return float64(item), true
	case int64:
		return float64(item), true
	case string:
		if number, err := strconv.ParseFloat(strings.TrimSpace(item), 64); err == nil {
			return number, true
		}
	}
	return 0, false
}

// pyStr 是 Python `str()` 的标量子集（容器类型给空串，与 `internal/intake` 同一条口径）。
func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case json.Number:
		return item.String()
	case float64:
		// P3 第九块：收敛到共享原语（Python `str(float)` == `repr(float)`，含小写 `nan`/`inf`）。
		// 原来这里用 Go `'g'` 档：阈值 6（Python 是 16）⇒ `|exp| >= 6` 分叉（第 196 / 198 条）。
		return pyjson.FormatRepr(item)
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	}
	return ""
}
