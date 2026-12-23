package agent

import (
	"math"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// `[agent]` 配置段的取值口径（`prompt.md` §3.11「数值即契约」）。
//
// 三个纪律（都是 §10.4 第 158 / 178 条那一族"漏一档 = 静默失效"）：
//
//   - `int(x)` / `float(x)` / `bool(x)` / `x or d` 是**四种不同**的取值；
//   - **`json.Number` 那一档必须有**（真解码器给的就是它，`toml.Decode` 给的是 int64）；
//   - 键在但值为假（`0` / `""` / `false`）**不等于**键不在（`or` 兜底与默认值兜底是两档）。

// configSection 复刻 `ctx.config.get("agent") or {}`。
func configSection(cfg map[string]any) map[string]any {
	if cfg == nil {
		return map[string]any{}
	}
	value, present := cfg["agent"]
	if !present {
		return map[string]any{}
	}
	section, ok := value.(map[string]any)
	if !ok || len(section) == 0 {
		return map[string]any{}
	}
	return section
}

// cfgValue 复刻 `d.get(key, default)`（**只在键不存在时**回落 —— 键在但值为空仍取空）。
func cfgValue(cfg map[string]any, key string, fallback any) any {
	if cfg == nil {
		return fallback
	}
	value, present := cfg[key]
	if !present {
		return fallback
	}
	return value
}

// intValue 复刻 `int(x)` 的容错子集（认 `json.Number` / 各整数 / 浮点 / 数字串）。
func intValue(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case bool:
		if typed {
			return 1, true
		}
		return 0, true
	case string:
		return parseIntLiteral(typed)
	}
	if number, ok := numberText(value); ok {
		if parsed, ok := parseIntLiteral(number); ok {
			return parsed, true
		}
		if float, ok := parseFloatLiteral(number); ok {
			return int(float), true
		}
	}
	return 0, false
}

// cfgInt 复刻 `int(d.get(key, default))`。
func cfgInt(cfg map[string]any, key string, fallback int) int {
	value := cfgValue(cfg, key, fallback)
	if parsed, ok := intValue(value); ok {
		return parsed
	}
	return fallback
}

// cfgIntOr 复刻 `int(d.get(key, default) or 0)`。
func cfgIntOr(cfg map[string]any, key string, fallback int) int {
	value := cfgValue(cfg, key, fallback)
	if isFalsy(value) {
		return 0
	}
	if parsed, ok := intValue(value); ok {
		return parsed
	}
	return fallback
}

// floatValue 复刻 `float(x)`（容错子集，语义同 `intValue`）。
func floatValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case float64:
		return typed, true
	case bool:
		if typed {
			return 1, true
		}
		return 0, true
	case string:
		if parsed, ok := parseFloatLiteral(typed); ok {
			return parsed, true
		}
	}
	if number, ok := numberText(value); ok {
		if parsed, ok := parseFloatLiteral(number); ok {
			return parsed, true
		}
	}
	return 0, false
}

// cfgFloatOr 复刻 `float(d.get(key, default) or default)`。
func cfgFloatOr(cfg map[string]any, key string, fallback float64) float64 {
	value := cfgValue(cfg, key, fallback)
	if isFalsy(value) {
		return fallback
	}
	if parsed, ok := floatValue(value); ok {
		return parsed
	}
	return fallback
}

// cfgBool 复刻 `bool(d.get(key, default))`（Python 真值判定）。
func cfgBool(cfg map[string]any, key string, fallback bool) bool {
	value := cfgValue(cfg, key, fallback)
	return !isFalsy(value)
}

// usageInt 复刻 `int(usage.get(key) or 0)`：`usage` 是 `result.usage or {}`。
func usageInt(usage any, key string) int {
	switch typed := usage.(type) {
	case *pyjson.Object:
		if typed == nil {
			return 0
		}
		value, present := typed.Get(key)
		if !present {
			return 0
		}
		return pyIntOr(value, 0)
	case map[string]any:
		value, present := typed[key]
		if !present {
			return 0
		}
		return pyIntOr(value, 0)
	}
	return 0
}

// parseFloatLiteral 复刻 Python 的 `float("…")`（含 `nan` / `inf` / `Infinity` 三种拼写）。
func parseFloatLiteral(text string) (float64, bool) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "nan", "+nan", "-nan":
		return math.NaN(), true
	case "inf", "+inf", "infinity", "+infinity":
		return math.Inf(1), true
	case "-inf", "-infinity":
		return math.Inf(-1), true
	}
	parsed, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}
