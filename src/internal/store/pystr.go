package store

import (
	"encoding/json"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

func pyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return pyFloatStr(x)
	case json.Number:
		return x.String()
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = pyRepr(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *pyjson.Object:
		if x == nil {
			return "None"
		}
		parts := make([]string, 0, x.Len())
		for _, f := range x.Fields() {
			parts = append(parts, pyRepr(f.Key)+": "+pyRepr(f.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		obj := pyjson.NewObject()
		for k, val := range x {
			obj.Set(k, val)
		}
		return pyStr(obj)
	default:
		return "" // 未知类型：Python 侧不会出现（payload 只来自 JSON）
	}
}

func pyRepr(v any) string {
	if s, ok := v.(string); ok {
		quoted := strings.ReplaceAll(s, `\`, `\\`)
		quoted = strings.ReplaceAll(quoted, `'`, `\'`)
		return "'" + quoted + "'"
	}
	return pyStr(v)
}

func pyFloatStr(f float64) string {
	return pyjson.FormatRepr(f)
}
