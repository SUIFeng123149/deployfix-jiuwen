package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// sha256Hex 算字节的 sha256（`install.json` 的逐文件摘要用它）。
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func objOf(value any) *pyjson.Object {
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	return obj
}

func mustGet(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func pyStr(obj *pyjson.Object, key string) string { return pyStrOf(mustGet(obj, key)) }

func pyStrOf(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func envOr(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func headStrings(items []string, limit int) []string {
	if limit >= 0 && len(items) > limit {
		return items[:limit]
	}
	return items
}

func pyListRepr(items []string) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, pyStrRepr(item))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func pyStrRepr(text string) string {
	quote := "'"
	if strings.Contains(text, "'") && !strings.Contains(text, `"`) {
		quote = `"`
	}
	var b strings.Builder
	b.WriteString(quote)
	for _, r := range text {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case string(r) == quote:
			b.WriteString(`\` + quote)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(quote)
	return b.String()
}

func crlf(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }

func zipPathIllegal(name string) bool {
	if strings.HasPrefix(name, "/") {
		return true
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

const installedVersionPattern = `\d+\.\d+(\.\d+)*`

func sortStrings(items []string) { sort.Strings(items) }

func pyOr(value any, fallback any) any {
	if isFalsy(value) {
		return fallback
	}
	return value
}

func isFalsy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case bool:
		return !typed
	case string:
		return typed == ""
	case json.Number:
		literal := typed.String()
		if number, err := typed.Int64(); err == nil {
			return number == 0
		}
		if number, err := strconv.ParseFloat(literal, 64); err == nil {
			return number == 0
		}
		return false
	case int:
		return typed == 0
	case int64:
		return typed == 0
	case float64:
		return typed == 0
	case []any:
		return len(typed) == 0
	case []string:
		return len(typed) == 0
	case *pyjson.Object:
		return typed == nil || typed.Len() == 0
	}
	return false
}
