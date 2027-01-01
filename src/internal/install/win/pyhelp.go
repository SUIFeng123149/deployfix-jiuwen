package win

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

func hostpathAsPosix(path string) string { return hostpath.AsPosix(path) }
func hostpathParent(path string) string  { return hostpath.Parent(path) }
func hostpathName(path string) string    { return hostpath.Name(path) }
func concatPath(base string, part string) string {
	return hostpath.Concat(base, part)
}

var versionPattern = regexp.MustCompile(`[0-9]+\.[0-9]+(?:\.[0-9]+)*`)

func VersionMatchesAll(text string) []string { return versionPattern.FindAllString(text, -1) }

func VersionMatchesLast(text string) string {
	matches := VersionMatchesAll(text)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1]
}

func VersionMatchesFirst(text string) string {
	found := versionPattern.FindString(text)
	return found
}

// ── `_version_key`（`bundled_engine_zip` 的排序键）──────────────────────────

func versionKeyNumbers(stem string) []int {
	matches := regexp.MustCompile(`[0-9]+`).FindAllString(stem, -1)
	if len(matches) == 0 {
		return []int{0}
	}
	out := make([]int, 0, len(matches))
	for _, item := range matches {
		value, err := strconv.Atoi(item)
		if err != nil {
			value = 0
		}
		out = append(out, value)
	}
	return out
}

func compareVersionKey(left []int, right []int) int {
	limit := len(left)
	if len(right) < limit {
		limit = len(right)
	}
	for index := 0; index < limit; index++ {
		if left[index] != right[index] {
			if left[index] < right[index] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(left) < len(right):
		return -1
	case len(left) > len(right):
		return 1
	}
	return 0
}

func maxByVersionKey(paths []string) string {
	best := ""
	var bestKey []int
	for _, path := range paths {
		key := versionKeyNumbers(stemOf(path))
		if best == "" {
			best, bestKey = path, key
			continue
		}
		order := compareVersionKey(key, bestKey)
		if order > 0 || (order == 0 && baseNameOf(path) > baseNameOf(best)) {
			best, bestKey = path, key
		}
	}
	return best
}

// ── Python 假值 / 取值 ─────────────────────────────────────────────────────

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
		number, err := typed.Float64()
		if err != nil {
			return typed.String() != ""
		}
		return number != 0
	case []any:
		return len(typed) > 0
	case *pyjson.Object:
		return typed != nil && len(typed.Fields()) > 0
	}
	return true
}

// pyGet 取保序对象里的一个字段（`obj.get(key)`）。
func pyGet(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func pyStr(obj *pyjson.Object, key string) string {
	switch typed := pyGet(obj, key).(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case int64:
		return strconv.FormatInt(typed, 10)
	case json.Number:
		return typed.String()
	case float64:
		return pyjson.FormatRepr(typed)
	}
	return ""
}

func pyInt(obj *pyjson.Object, key string) int64 {
	switch typed := pyGet(obj, key).(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	case json.Number:
		value, err := typed.Int64()
		if err == nil {
			return value
		}
		asFloat, floatErr := typed.Float64()
		if floatErr != nil {
			return 0
		}
		return int64(asFloat)
	case string:
		value, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return 0
		}
		return value
	}
	return 0
}

// pyDict 取一个 dict 字段（不是 dict 时回空表）。
func pyDict(obj *pyjson.Object, key string) *pyjson.Object {
	if typed, ok := pyGet(obj, key).(*pyjson.Object); ok && typed != nil {
		return typed
	}
	return pyjson.NewObject()
}

func pySizeMB(size int64) float64 {
	return roundHalfEven(float64(size)/1048576.0, 1)
}

func roundHalfEven(value float64, digits int) float64 {
	scale := 1.0
	for index := 0; index < digits; index++ {
		scale *= 10
	}
	scaled := value * scale
	floor := float64(int64(scaled))
	if scaled < 0 && float64(int64(scaled)) != scaled {
		floor = float64(int64(scaled) - 1)
	}
	diff := scaled - floor
	var rounded float64
	switch {
	case diff > 0.5:
		rounded = floor + 1
	case diff < 0.5:
		rounded = floor
	default:
		// 恰好 .5：Go/CPython 都按"取到偶数"。
		if int64(floor)%2 == 0 {
			rounded = floor
		} else {
			rounded = floor + 1
		}
	}
	return rounded / scale
}

func runeLength(text string) int { return utf8.RuneCountInString(text) }
