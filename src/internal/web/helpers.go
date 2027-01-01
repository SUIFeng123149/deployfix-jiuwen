package web

import (
	"encoding/json"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

func pyTextValue(value any) string {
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
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return pyjson.FormatRepr(item)
	case []any:
		return "[" + strings.Join(pyReprAll(item), ", ") + "]"
	case *pyjson.Object:
		if item == nil {
			return "None"
		}
		fields := item.Fields()
		parts := make([]string, 0, len(fields))
		for _, field := range fields {
			parts = append(parts, "'"+field.Key+"': "+pyTextValue(field.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sortStrings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, "'"+key+"': "+pyTextValue(item[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return ""
}

func pyReprAll(items []any) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, pyTextValue(item))
	}
	return out
}

func pyTruthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		number, err := item.Float64()
		return err != nil || number != 0
	case float64:
		return item != 0
	case int:
		return item != 0
	case int64:
		return item != 0
	case []any:
		return len(item) != 0
	case []string:
		return len(item) != 0
	case map[string]any:
		return len(item) != 0
	case *pyjson.Object:
		return item != nil && len(item.Fields()) != 0
	}
	return true
}

func pyStrOr(value any) string {
	if !pyTruthy(value) {
		return ""
	}
	return pyTextValue(value)
}

func pyIntOrZero(value any) int {
	if !pyTruthy(value) {
		return 0
	}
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
		if number, err := strconv.Atoi(strings.TrimSpace(item)); err == nil {
			return number
		}
		return 0
	}
	return 0
}

func pyFloatOrZero(value any) float64 {
	if !pyTruthy(value) {
		return 0
	}
	switch item := value.(type) {
	case int:
		return float64(item)
	case int64:
		return float64(item)
	case float64:
		return item
	case json.Number:
		if number, err := item.Float64(); err == nil {
			return number
		}
		return 0
	case string:
		if number, err := strconv.ParseFloat(strings.TrimSpace(item), 64); err == nil {
			return number
		}
		return 0
	}
	return 0
}

func sortStrings(items []string) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j] < items[j-1]; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

func itoa(value int) string { return strconv.Itoa(value) }

func atoiStrict(text string) (int, error) { return strconv.Atoi(text) }
