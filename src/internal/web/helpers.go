package web

// 本文件是 `internal/web` 内部的一小组"Python 语义"助手。
//
// `internal/httpapi` 里已经有一份同族实现（`pyStrOr` / `isPyFalsy` / `pyStr`），但那是
// **包内私有**的，而这一层的两个纯函数面（`deploy_mode` / `deploy_options`）与
// `_selfcheck_payload` 的 `or` 口径都要用同一套语义。**不许 `import httpapi` 再暴露它们**
// （那会把 httpapi 的内部实现变成跨包契约）——所以这里只保留**这一层真正用到的那几档**，
// 并逐条写明对应参考实现里的哪一句。

import (
	"encoding/json"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// pyTextValue 复刻 Python 的 `str(value)` 的标量档（`deploy_mode.normalize` /
// `deploy_options.parse_port` 的 `str(value).strip()` 那一句用）。
//
// 与 `fmt.Sprint` 的差别就在这几档：`True`（不是 `true`）、`None`（不是 `<nil>`）、
// 整数值浮点带 `.0`、`json.Number` 原样保留字面量（§10.4 第 148 条同族）。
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
		// P3 第九块：收敛到共享原语（`pyjson.FormatRepr` = Python `str(float)` / `repr(float)`）。
		// 原来这里自己写了一遍 `'g'` 档 + "无 `.`/`e` 补 `.0`"：阈值是 Go 的 6（Python 是 16），
		// 且非有限值会退化成 `NaN` / `+Inf`（Python 是 `nan` / `inf`）—— 两处都错（第 196 / 198 条）。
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

// pyTruthy 复刻 `if x:` 的那一档（**含 `json.Number`**，§10.4 第 64 / 127 条）。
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

// pyStrOr 复刻 `str(x or "")`（**含 `or` 的假值语义**）。
func pyStrOr(value any) string {
	if !pyTruthy(value) {
		return ""
	}
	return pyTextValue(value)
}

// pyIntOrZero 复刻 `int(meta.get("mem_mb") or 0)`。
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

// pyFloatOrZero 复刻 `float(meta.get("disk_gb") or 0.0)`。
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

// itoa / atoiStrict 只服务 `deploy_options` 的两处文本档（与 `internal/httpapi` 的同名
// 助手同形 —— 那两份是包内私有的，不许跨包引用）。
func itoa(value int) string { return strconv.Itoa(value) }

func atoiStrict(text string) (int, error) { return strconv.Atoi(text) }
