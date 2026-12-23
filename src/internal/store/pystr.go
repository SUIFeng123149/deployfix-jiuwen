package store

import (
	"encoding/json"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// pyStr 复刻 Python 的 `str(value)` —— 会话表里 `stack` 这一列是 `str(parsed.get("stack") or "")`，
// 所以非字符串的 stack（老库手改、脏数据）也要给出与 Python **同形**的文本，不能自己发明格式。
func pyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return pyFloatStr(x)
	case json.Number:
		return x.String()
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = pyRepr(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *pyjson.Object:
		if x == nil {
			return "None"
		}
		parts := make([]string, 0, x.Len())
		for _, f := range x.Fields() {
			parts = append(parts, pyRepr(f.Key)+": "+pyRepr(f.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		obj := pyjson.NewObject()
		for k, val := range x {
			obj.Set(k, val)
		}
		return pyStr(obj)
	default:
		return "" // 未知类型：Python 侧不会出现（payload 只来自 JSON）
	}
}

// pyRepr 复刻 Python 的 `repr(value)`（dict/list 里的字符串带单引号）。
func pyRepr(v any) string {
	if s, ok := v.(string); ok {
		quoted := strings.ReplaceAll(s, `\`, `\\`)
		quoted = strings.ReplaceAll(quoted, `'`, `\'`)
		return "'" + quoted + "'"
	}
	return pyStr(v)
}

// pyFloatStr 复刻 Python 的 `str(float)`：整数值带 `.0`，特值用 nan/inf。
//
// P3 第九块：**收敛到共享原语** `pyjson.FormatRepr` —— 有限值那档原来自己写了一遍 Go `'g'`
// 档（阈值 6，Python 是 16 ⇒ `|exp| >= 6` 分叉，`go-lessons.md` 第 196 条）；
// 非有限值那三档本来就是对的（Python `str(float)` 就是小写 `nan`/`inf`/`-inf`），
// 现在由共享原语统一持有 —— 不再有"两份都错得一样"或"一份对一份错"的空间（第 198 条）。
func pyFloatStr(f float64) string {
	return pyjson.FormatRepr(f)
}
