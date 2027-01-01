package toolchain

import (
	"encoding/json"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return ""
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return pyjson.FormatFloat(item)
	case json.Number:
		return item.String()
	}
	return ""
}

func orStr(value any, fallback string) string {
	if !truthyOf(value) {
		return fallback
	}
	return pyStr(value)
}

func truthyOf(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return number != 0
		}
		if number, err := item.Float64(); err == nil {
			return number != 0
		}
		return item.String() != ""
	case float64:
		return item != 0
	case int:
		return item != 0
	case int64:
		return item != 0
	case []any:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item != nil && item.Len() > 0
	}
	return true
}

func intOf(value any) int {
	switch item := value.(type) {
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number)
		}
		if number, err := item.Float64(); err == nil {
			return int(number)
		}
		return 0
	case string:
		text := strings.TrimSpace(item)
		if number, err := strconv.Atoi(text); err == nil {
			return number
		}
		if number, err := strconv.ParseFloat(text, 64); err == nil {
			return int(number)
		}
		return 0
	}
	return 0
}

func strListOf(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, pyStr(item))
	}
	return out
}

func sectionOf(config map[string]any, name string) map[string]any {
	if config == nil {
		return map[string]any{}
	}
	switch section := config[name].(type) {
	case map[string]any:
		if section == nil {
			return map[string]any{}
		}
		return section
	case *pyjson.Object:
		if section == nil {
			return map[string]any{}
		}
		out := make(map[string]any, section.Len())
		for _, field := range section.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return map[string]any{}
}
