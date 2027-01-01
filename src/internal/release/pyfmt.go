package release

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

func sortStrings(items []string) { sort.Strings(items) }

func formatFloatFixed(value float64, digits int) string {
	return strconv.FormatFloat(value, 'f', digits, 64)
}

func roundHalfEven(value float64) float64 {
	return math.RoundToEven(value)
}

func formatFloatPy(value float64) string { return pyjson.FormatFloat(value) }

// itoa 整数转文本。
func itoa(value int64) string { return strconv.FormatInt(value, 10) }

func pyFloatLiteral(value float64) string {
	if value == math.Trunc(value) && math.Abs(value) < 1e16 {
		return strconv.FormatFloat(value, 'f', 1, 64)
	}
	return pyjson.FormatFloat(value)
}

func objOf(value any) *pyjson.Object {
	item, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	return item
}

func toInt(value any) int64 {
	switch typed := value.(type) {
	case json.Number:
		if n, err := typed.Int64(); err == nil {
			return n
		}
		if f, err := typed.Float64(); err == nil {
			return int64(f)
		}
	case int:
		return int64(typed)
	case int32:
		return int64(typed)
	case int64:
		return typed
	case float64:
		return int64(typed)
	case bool:
		if typed {
			return 1
		}
		return 0
	case string:
		trimmed := strings.TrimSpace(typed)
		if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return n
		}
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

func pyTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case json.Number:
		return typed.String() != "" && typed.String() != "0"
	case []any:
		return len(typed) > 0
	case *pyjson.Object:
		return typed != nil && typed.Len() > 0
	}
	return true
}
