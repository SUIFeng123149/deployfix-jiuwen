package ui

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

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
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return pyjson.FormatRepr(item)
	case json.Number:
		return item.String()
	case []any:
		parts := make([]string, 0, len(item))
		for _, elem := range item {
			parts = append(parts, pyRepr(elem))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *pyjson.Object:
		if item == nil {
			return "None"
		}
		parts := make([]string, 0, item.Len())
		for _, field := range item.Fields() {
			parts = append(parts, pyRepr(field.Key)+": "+pyRepr(field.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		obj := pyjson.NewObject()
		for key, val := range item {
			obj.Set(key, val)
		}
		return pyStr(obj)
	default:
		return "<" + fmt.Sprintf("%v", value) + ">"
	}
}

func pyRepr(value any) string {
	if text, ok := value.(string); ok {
		quoted := strings.ReplaceAll(text, `\`, `\\`)
		quoted = strings.ReplaceAll(quoted, `'`, `\'`)
		return "'" + quoted + "'"
	}
	if list, ok := value.([]any); ok {
		parts := make([]string, 0, len(list))
		for _, item := range list {
			parts = append(parts, pyRepr(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return pyStr(value)
}

func pyTruthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case int:
		return item != 0
	case int64:
		return item != 0
	case float64:
		return item != 0
	case json.Number:
		number, err := item.Float64()
		return err != nil || number != 0
	case []any:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item != nil && item.Len() > 0
	default:
		return true
	}
}

func pyGet(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func pyIntOr(value any, fallback int) (int, bool) {
	if !pyTruthy(value) {
		return fallback, true
	}
	switch item := value.(type) {
	case int:
		return item, true
	case int64:
		return int(item), true
	case float64:
		if math.IsNaN(item) || math.IsInf(item, 0) {
			return 0, false
		}
		return int(item), true
	case bool:
		if item {
			return 1, true
		}
		return 0, true
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number), true
		}
		if number, err := item.Float64(); err == nil {
			return int(number), true
		}
		return 0, false
	case string:
		number, err := strconv.ParseInt(strings.TrimSpace(item), 10, 64)
		if err != nil {
			return 0, false
		}
		return int(number), true
	default:
		return 0, false
	}
}

func pyTrimSpace(text string) string {
	return strings.TrimFunc(text, func(r rune) bool {
		if r <= 0x7f {
			switch r {
			case ' ', '\t', '\n', '\v', '\f', '\r', 0x1c, 0x1d, 0x1e, 0x1f:
				return true
			}
			return false
		}
		return pyIsSpace(r)
	})
}

// pyIsSpace 是 Python `str.isspace()` 认可的非 ASCII 空白（`\x85`、U+00A0、U+2000–U+200A…）。
func pyIsSpace(r rune) bool {
	switch r {
	case 0x85, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

func pyLower(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, text)
}
