package toolchain

import (
	"encoding/json"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// Python 值语义的小工具（`str()` / 真值 / `int()` / `tuple(x or ())`）。
//
// 与 `internal/capabilities` 里那几个同名小工具是**同源的两份**：那一层吃的是能力表里的 JSON
// 形状，这一层吃的是 TOML 解出来的 Go 值（`int64` / `float64` / `[]any`）与用户配置。
// 两边都各自标注了口径，别把其中一份"顺手"删掉。

// pyStr 是 Python `str(x)` 的**标量子集**（表与配置里的值只会是 str/bool/数字/null）。
//
// `None` → `""`（参考实现在这些位置写的都是 `x or ""` 或 `str(x or ...)`，None 与空串同义）；
// 容器类型（list/dict）给空串 —— **登记在案的不完整**：Python 的 `str([1])` 是 `"[1]"`。
// 真表与真配置里这些位置永远是标量，故未进金标。
func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return ""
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
		return pyjson.FormatFloat(item)
	case json.Number:
		return item.String()
	}
	return ""
}

// orStr 复刻 `str(raw.get(key) or fallback)`：**空串 / 0 / false / None 都落到 fallback**
// （TOML 表里的 `bin = ""`、`title = ""` 这类"显式空"走的就是这条路）。
func orStr(value any, fallback string) string {
	if !truthyOf(value) {
		return fallback
	}
	return pyStr(value)
}

// truthyOf 是 Python `bool(x)` 的真值判定（表与配置里出现的那几种类型）。
//
// **`json.Number` 也要认**：能力表那批踩过"`0` 被当成有个值"（§10.4 第 64 条）。
func truthyOf(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return number != 0
		}
		if number, err := item.Float64(); err == nil {
			return number != 0
		}
		return item.String() != ""
	case float64:
		return item != 0
	case int:
		return item != 0
	case int64:
		return item != 0
	case []any:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item != nil && item.Len() > 0
	}
	return true
}

// intOf 复刻 `int(x or 0)`：数字直接取整（浮点**截断**）、字符串按十进制解析、其余 0。
func intOf(value any) int {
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
		text := strings.TrimSpace(item)
		if number, err := strconv.Atoi(text); err == nil {
			return number
		}
		if number, err := strconv.ParseFloat(text, 64); err == nil {
			return int(number)
		}
		return 0
	}
	return 0
}

// strListOf 复刻 `tuple(str(x) for x in (raw.get(key) or ()))`：缺键 / 非列表 → 空。
//
// **登记在案的差异**：Python 的 `tuple("abc")` 会把字符串拆成字符（`('a','b','c')`），
// 这里非 `[]any` 一律给空表 —— 真表里这些键永远是数组，故未进金标。
func strListOf(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, pyStr(item))
	}
	return out
}

// sectionOf 复刻 `(config or {}).get(name) or {}`：配置整体可为 null，段本身也可为 null。
//
// **认两种容器**（§10.4 第 76 条）：配置从 TOML 来是 `map[string]any`（含嵌套段），
// 从 HTTP 请求体/能力表来是 `*pyjson.Object`（`capabilities.mapOf` 只转顶层，嵌套原样带过来）
// —— 只认一种会让段**静默变空**（于是"自动安装开着"被读成"没开"，结论全跑偏）。
func sectionOf(config map[string]any, name string) map[string]any {
	if config == nil {
		return map[string]any{}
	}
	switch section := config[name].(type) {
	case map[string]any:
		if section == nil {
			return map[string]any{}
		}
		return section
	case *pyjson.Object:
		if section == nil {
			return map[string]any{}
		}
		out := make(map[string]any, section.Len())
		for _, field := range section.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return map[string]any{}
}
