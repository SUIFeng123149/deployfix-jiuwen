package pyyaml

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"deployfix/src/internal/pyjson"
)

func ShapeOf(value any) any {
	switch item := value.(type) {
	case nil:
		return []any{"none"}
	case bool:
		if item {
			return []any{"bool", "true"}
		}
		return []any{"bool", "false"}
	case int:
		return []any{"int", strconv.Itoa(item)}
	case int32:
		return []any{"int", strconv.FormatInt(int64(item), 10)}
	case int64:
		return []any{"int", strconv.FormatInt(item, 10)}
	case uint64:
		return []any{"int", strconv.FormatUint(item, 10)}
	case json.Number:
		return []any{"int", item.String()}
	case float64:
		return []any{"float", PyFloatStr(item)}
	case float32:
		return []any{"float", PyFloatStr(float64(item))}
	case string:
		return []any{"str", item}
	case []byte:
		return []any{"bytes", fmt.Sprintf("%x", item)}
	case []any:
		out := make([]any, 0, len(item)+1)
		out = append(out, "list")
		for _, entry := range item {
			out = append(out, ShapeOf(entry))
		}
		return out
	case *pyjson.Object:
		out := []any{"dict"}
		if item != nil {
			for _, field := range item.Fields() {
				out = append(out, []any{field.Key, ShapeOf(field.Value)})
			}
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := []any{"dict"}
		for _, key := range keys {
			out = append(out, []any{key, ShapeOf(item[key])})
		}
		return out
	}
	return []any{"unsupported", fmt.Sprintf("%T", value)}
}
