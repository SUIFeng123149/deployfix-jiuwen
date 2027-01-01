package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"deployfix/src/internal/pyjson"
)

func parseCIMItems(text string) ([]map[string]any, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		trimmed = "[]"
	}
	decoded, err := pyjson.Decode([]byte(trimmed))
	if err != nil {
		return nil, err
	}
	switch value := decoded.(type) {
	case []any:
		out := make([]map[string]any, 0, len(value))
		for _, item := range value {
			out = append(out, asMap(item))
		}
		return out, nil
	case *pyjson.Object:
		return []map[string]any{asMap(value)}, nil
	}
	return nil, fmt.Errorf("CIM 输出既不是对象也不是数组")
}

func asMap(value any) map[string]any {
	switch item := value.(type) {
	case map[string]any:
		return item
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return map[string]any{}
}

func asString(value any) string {
	switch item := value.(type) {
	case nil:
		return ""
	case string:
		return item
	case bool:
		if !item {
			return ""
		}
		return "True"
	case json.Number:
		return item.String()
	case float64:
		return pyjson.FormatFloat(item)
	case int:
		return fmt.Sprintf("%d", item)
	default:
		return fmt.Sprint(item)
	}
}

func errorKind(err error) string {
	if err == nil {
		return "error"
	}
	if pathErr, ok := err.(*os.PathError); ok {
		_ = pathErr
		return "OSError"
	}
	return fmt.Sprintf("%T", err)
}
