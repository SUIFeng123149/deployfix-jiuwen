package agent

import (
	"math"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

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

func cfgInt(cfg map[string]any, key string, fallback int) int {
	value := cfgValue(cfg, key, fallback)
	if parsed, ok := intValue(value); ok {
		return parsed
	}
	return fallback
}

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

func cfgBool(cfg map[string]any, key string, fallback bool) bool {
	value := cfgValue(cfg, key, fallback)
	return !isFalsy(value)
}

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
