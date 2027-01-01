package llm

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

type ProviderConfig struct {
	Name     string
	BaseURL  string
	Model    string
	APIKey   string
	Priority int
}

var (
	// ErrLLMSectionNotTable `[llm]` 段不是表。
	ErrLLMSectionNotTable = errors.New("[llm] 段不是表（参考实现会抛 AttributeError；请检查 config.toml）")
	// ErrProviderRowNotTable `[[llm.providers]]` 里有一行不是表。
	ErrProviderRowNotTable = errors.New("llm.providers 里有一行不是表（请检查 config.toml 的 [[llm.providers]] 块）")
	// ErrProviderRowsNotList `llm.providers` 不是表数组。
	ErrProviderRowsNotList = errors.New("llm.providers 不是表数组（应当是一串 [[llm.providers]] 块）")
)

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
	sort.SliceStable(providers, func(i, j int) bool {
		return providers[i].Priority < providers[j].Priority
	})
	return providers, nil
}

// ForConfigOptions 是 `gateway_for_config` 的关键字参数。
type ForConfigOptions struct {
	RetriesPerProvider *int
	// Timeout 显式超时（秒）；nil = 取 `[llm].timeout_s`。
	Timeout   *float64
	Transport any
}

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

func IsOllamaProvider(provider ProviderConfig) bool {
	host := strings.ToLower(provider.BaseURL)
	return strings.Contains(host, "11434") || strings.Contains(host, "ollama") ||
		strings.Contains(host, "localhost") || strings.Contains(host, "127.0.0.1")
}

// ── Python 值语义小工具 ─────────────────────────────────────────────────────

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
		return pyjson.FormatRepr(item)
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	}
	return ""
}
