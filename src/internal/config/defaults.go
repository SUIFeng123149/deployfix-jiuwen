package config

import (
	_ "embed"
	"fmt"

	"github.com/BurntSushi/toml"
)

// defaultConfigTOML 是默认配置模板。**它是从 Python 的 `config.DEFAULT_CONFIG_TOML`
// 生成的**（`testdata/golden/config/regen.py`），并由金标守住"逐字节一致"：
// 新装用户拿到的 `config.toml` 必须与 0.56.53 生成的**完全同一份文本**（含注释）。
//
//go:embed default_config.toml
var defaultConfigTOML string

// DefaultConfigTOML 返回默认配置模板原文。
func DefaultConfigTOML() string { return defaultConfigTOML }

// defaults 是模板解析后的结构，并去掉仅用于旧版模板兼容的限制字段。
// 默认模板本身仍保持与原版逐字节一致，避免升级时改写用户的 config.toml。
var defaults = withoutRemovedLimits(mustParse(defaultConfigTOML))

var removedLimitPaths = map[string][]string{
	"agent": {
		"max_iterations",
		"continuation_rounds",
		"max_continuations",
	},
	"approval": {
		"timeout_s",
	},
}

func withoutRemovedLimits(table map[string]any) map[string]any {
	for section, keys := range removedLimitPaths {
		value, present := table[section]
		if !present {
			continue
		}
		sub, ok := value.(map[string]any)
		if !ok {
			continue
		}
		sub = DeepCopyMap(sub)
		for _, key := range keys {
			delete(sub, key)
		}
		table[section] = sub
	}
	return table
}

// Defaults 返回默认配置（深拷贝 —— 调用方可能就地改，别污染包级状态）。
func Defaults() map[string]any { return DeepCopyMap(defaults) }

// DefaultsCanonical 便于自检/对账：默认配置的规范化文本。
func mustParse(text string) map[string]any {
	var out map[string]any
	if _, err := toml.Decode(text, &out); err != nil {
		panic(fmt.Sprintf("默认配置模板解析失败（embed 的 default_config.toml 坏了）：%v", err))
	}
	return out
}

// ParseTOML 解析 TOML 文本；失败返回 *ConfigError（调用方按 Python 的 TOMLDecodeError 语义处理）。
func ParseTOML(text string, origin string) (map[string]any, error) {
	var out map[string]any
	if _, err := toml.Decode(text, &out); err != nil {
		return nil, &ConfigError{Msg: fmt.Sprintf("配置文件解析失败: %s — %v", origin, err)}
	}
	return withoutRemovedLimits(out), nil
}

// DeepMerge 递归合并：override 优先，嵌套 map 逐层合并（对应 Python `_deep_merge`）。
func DeepMerge(base, override map[string]any) map[string]any {
	base = withoutRemovedLimits(DeepCopyMap(base))
	override = withoutRemovedLimits(DeepCopyMap(override))
	out := make(map[string]any, len(base)+len(override))
	for k, v := range base {
		out[k] = v
	}
	for key, value := range override {
		sub, valueIsMap := value.(map[string]any)
		existing, existingIsMap := out[key].(map[string]any)
		if valueIsMap && existingIsMap {
			out[key] = DeepMerge(existing, sub)
			continue
		}
		out[key] = value
	}
	return out
}

// DeepCopyMap 递归复制（map / []any 都会新建）。
func DeepCopyMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = DeepCopyValue(v)
	}
	return out
}

// DeepCopyValue 递归复制单个值。
func DeepCopyValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return DeepCopyMap(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = DeepCopyValue(item)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(x))
		for i, item := range x {
			out[i] = DeepCopyMap(item)
		}
		return out
	default:
		return v
	}
}
