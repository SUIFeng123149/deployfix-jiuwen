package httpapi

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"

	"deployfix/src/internal/pyjson"
)

func mkdirAllPrivate(path string) error {
	return os.MkdirAll(path, 0o700)
}

func writeFilePrivate(path, text string) error {
	return os.WriteFile(path, []byte(text), 0o600)
}

// defaultGetenv 生产用闸门读取（`os.Getenv`）。
func defaultGetenv(name string) string { return os.Getenv(name) }

func asIntValue(value any) int {
	switch item := value.(type) {
	case int:
		return item
	case int32:
		return int(item)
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
	}
	return 0
}

func parseIntText(text string) (int, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0, false
	}
	return value, true
}

// itoa 十进制文本（SSE 的 `id:` 行用）。
func itoa(value int) string { return strconv.Itoa(value) }

func pyStrOr(value any) string {
	if isPyFalsy(value) {
		return ""
	}
	return pyStr(value)
}

func isPyFalsy(value any) bool {
	switch item := value.(type) {
	case nil:
		return true
	case bool:
		return !item
	case string:
		return item == ""
	case json.Number:
		number, err := item.Float64()
		return err == nil && number == 0
	case float64:
		return item == 0
	case int:
		return item == 0
	case int64:
		return item == 0
	case []any:
		return len(item) == 0
	case map[string]any:
		return len(item) == 0
	}
	return false
}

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
	case json.Number:
		return item.String()
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return pythonFloatText(item)
	case []any:
		parts := make([]string, 0, len(item))
		for _, entry := range item {
			parts = append(parts, pyRepr(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		return "{" + strings.Join(sortedKeyReprs(item), ", ") + "}"
	}
	return ""
}

func pythonFloatText(value float64) string {
	return pyjson.FormatRepr(value)
}

func pyRepr(value any) string {
	if text, ok := value.(string); ok {
		return "'" + text + "'"
	}
	return pyStr(value)
}

func sortedKeyReprs(item map[string]any) []string {
	keys := make([]string, 0, len(item))
	for key := range item {
		keys = append(keys, key)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, "'"+key+"': "+pyRepr(item[key]))
	}
	return out
}

func hasWhitespace(text string) bool {
	for _, r := range text {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

// pyTypeNamer 让"人话错误类型名"由错误自己给（Python 侧是 `type(exc).__name__`）。
type pyTypeNamer interface{ PyTypeName() string }

func errorTypeName(err error) string {
	if err == nil {
		return "NoneType: None"
	}
	if named, ok := err.(pyTypeNamer); ok {
		return named.PyTypeName() + ": " + err.Error()
	}
	name := strings.TrimPrefix(fmt.Sprintf("%T", err), "*")
	if index := strings.LastIndex(name, "."); index >= 0 {
		name = name[index+1:]
	}
	return name + ": " + err.Error()
}
