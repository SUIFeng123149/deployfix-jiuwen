package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/store"
)

func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case bool:
		if item {
			return "True"
		}
		return "False"
	case string:
		return item
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return formatPyFloat(item)
	case json.Number:
		return item.String()
	case []any:
		parts := make([]string, 0, len(item))
		for _, entry := range item {
			parts = append(parts, pyRepr(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any, *pyjson.Object:
		return pyRepr(item)
	}
	return fmt.Sprint(value)
}

func pyStrOr(value any, fallback string) string {
	if !truthy(value) {
		return fallback
	}
	return pyStr(value)
}

func pyRepr(value any) string {
	switch item := value.(type) {
	case string:
		return pytext.Repr(item)
	case *pyjson.Object:
		parts := make([]string, 0, item.Len())
		for _, field := range item.Fields() {
			parts = append(parts, pyRepr(field.Key)+": "+pyRepr(field.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, pyRepr(key)+": "+pyRepr(item[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return pyStr(value)
	}
}

func formatPyFloat(value float64) string {
	return pyjson.FormatRepr(value)
}

func rowGet(row any, key string) any {
	value, _ := lookupKey(row, key)
	return value
}

func lookupKey(row any, key string) (any, bool) {
	switch item := row.(type) {
	case *pyjson.Object:
		return item.Get(key)
	case map[string]any:
		value, found := item[key]
		return value, found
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
	case int:
		return item != 0
	case int64:
		return item != 0
	case float64:
		return item != 0
	case json.Number:
		if integer, err := item.Int64(); err == nil {
			return integer != 0
		}
		if number, err := item.Float64(); err == nil {
			return number != 0
		}
		return item.String() != "" && item.String() != "0"
	case []any:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item.Len() > 0
	}
	return true
}

func asList(value any) []any {
	switch item := value.(type) {
	case nil:
		return nil
	case []any:
		return item
	case []string:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case []*pyjson.Object:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case []map[string]any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	}
	return nil
}

func joinAny(items []any, separator string) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, pyStr(item))
	}
	return strings.Join(parts, separator)
}

func durationText(createdAt, updatedAt any) string { return store.DurationText(createdAt, updatedAt) }

func tokensText(raw any) string {
	text, ok := raw.(string)
	if !ok || text == "" {
		return "—"
	}
	decoded, err := pyjson.Decode([]byte(text))
	if err != nil {
		return "—"
	}
	prompt := intNumber(rowGet(decoded, "prompt_tokens"))
	completion := intNumber(rowGet(decoded, "completion_tokens"))
	total := prompt + completion
	if total <= 0 {
		return "—"
	}
	if total >= 1000 {
		return strconv.FormatFloat(float64(total)/1000.0, 'f', 1, 64) + "k"
	}
	return strconv.Itoa(total)
}

func intNumber(value any) int {
	switch item := value.(type) {
	case json.Number:
		if integer, err := item.Int64(); err == nil {
			return int(integer)
		}
		if number, err := item.Float64(); err == nil {
			return int(number)
		}
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	}
	return 0
}

func objectOfMap(table map[string]any) *pyjson.Object {
	obj := pyjson.NewObject()
	for key, value := range table {
		obj.Set(key, objectValueOf(value))
	}
	return obj
}

// objectValueOf 递归折嵌套的 map / list（其余原样）。
func objectValueOf(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return objectOfMap(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, objectValueOf(item))
		}
		return out
	}
	return value
}
