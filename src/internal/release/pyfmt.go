package release

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// 这一份是**与 Python 数值 / 文本格式化逐字对齐**的小工具。它们单独一个文件是为了
// 让"哪里与 Python 的 `<x> or <默认>`、`{x:.0f}`、`str(x)` 不同"一眼能看见。

// sortStrings 原地字典序（复刻 `sorted()`：Go 的 `sort.Strings` 就是**字节序**，
// 而 Python 的 `sorted()` 按**码点**序 —— 对 ASCII 键完全一致；非 ASCII 平台键不会出现在
// 清单里，这里如实按字节序，登记在 docs 的有意差异里）。
func sortStrings(items []string) { sort.Strings(items) }

// formatFloatFixed 复刻 Python 的 `format(x, ".<digits>f")`（四舍五入到偶数）。
func formatFloatFixed(value float64, digits int) string {
	return strconv.FormatFloat(value, 'f', digits, 64)
}

// roundHalfEven 复刻 Python 的 `round()` / f-string 的 `.0f` 那条"四舍五入到偶数"
// （Go 的 `math.Round` 是"远离零" —— 两者在 `x.5` 上不同，§10.4 的"半偶舍入"教训同族）。
func roundHalfEven(value float64) float64 {
	return math.RoundToEven(value)
}

// formatFloatPy 复刻 `str(float)` 的常用子集（Python 打印 `1.0` 而不是 `1`）。
func formatFloatPy(value float64) string { return pyjson.FormatFloat(value) }

// itoa 整数转文本。
func itoa(value int64) string { return strconv.FormatInt(value, 10) }

// pyFloatLiteral 把浮点打成**Python `repr(float)` 风格**的字面量（`1758370000.0`）。
//
// 为什么需要：`json.dumps(1758370000.0)` 给的是 `1758370000.0`，而 Go 的
// `strconv.FormatFloat(x, 'g', -1, 64)` 会给 `1.75837e+09`。状态文件是**人也会看**的
// 文件，这个字节形状进契约（§10.4 第 135 条同族：数值→文本要显式分档）。
func pyFloatLiteral(value float64) string {
	if value == math.Trunc(value) && math.Abs(value) < 1e16 {
		// 普通区间（|x| < 1e16，且是整数）：Python 给的是定点 —— `1758370000.0`，
		// 而不是 `1.75837e+09`（`pyjson.FormatFloat` 走 `%g`，大数会给科学计数法）。
		return strconv.FormatFloat(value, 'f', 1, 64)
	}
	return pyjson.FormatFloat(value)
}

// objOf 把一个 JSON 值折成对象（**不是对象 → nil**）。
//
// 为什么不复用 `internal/golden.Obj`：那是**金标装载层**（读 cases.json / expected.json），
// 生产包反向依赖它会把"契约装载"拖进产品二进制里。这一条只有三行，就地写。
func objOf(value any) *pyjson.Object {
	item, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	return item
}

// toInt 复刻 `int(x)` 的常用子集：`json.Number`（整数字面量）、整数、浮点（截断）、字符串数字。
//
// **`json.Number` 必须单列一档**（§10.4 第 135 条：`pyjson.Decode` 把数字一律解成
// `json.Number`，`switch` 少一档就整段静默不生效）。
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

// pyTruthy 复刻 Python 的真值判断（空串 / 0 / 空容器都算假）——
// `or` 与 `if x:` 在参考实现里到处都是，**口径只有这一份**。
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
