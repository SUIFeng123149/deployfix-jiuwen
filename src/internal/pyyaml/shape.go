package pyyaml

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"deployfix/src/internal/pyjson"
)

// ShapeOf 把一个 YAML/Python 值折成"形状树"：**类型 + 值 + 键序**三件事一次说清。
//
// 它是 `testdata/golden/yaml` 的契约视图，也是查差异时最好用的一双眼：
//
//	["none"]                                None
//	["bool", "true"]                        True
//	["int", "90"]                           1:30（六十进制）
//	["float", "1.0"]                        1.0
//	["str", "yes"]                          引号里的 "yes"（不是布尔）
//	["list", …每一项的 shape…]               [a, b]
//	["dict", ["k", …shape…], ["k2", …]]      映射（**键序 = 声明序**）
//	["bytes", "6869"]                       PyYAML 的 `!!binary`（Go 侧是 raw 文本，见包注释）
//
// **为什么不用 JSON 值直接比**：`pyjson.CanonicalString` 会按键排序、按值归一数字
// （`1` 与 `1.0` 都成 `1`）—— 顺序类与类型类判据在它眼里是隐形的（docs §10.4 第 107 条）。
// 形状树把这两样都显式化了：`int` 与 `float` 分开、映射按声明序展开。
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
		// 只可能是"超出 int64 的整数"（见 parseInt）——十进制文本原样。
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
