package ui

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// ── "值 → 文本" 与 Python 真值表 ─────────────────────────────────────────────
//
// 参考实现的渲染层是**一堆 f-string**（`f"状态 → {event.payload.get('state')}"`），
// 所以"值怎么变成字"是**用户可见契约**的一部分：`None` 要打出 `None`、`True` 要打成 `True`、
// 整数取值要打成 `1`（不是 `1.0`）、dict 要打成 Python 的 `repr`（`{'a': 1}`）。
// 这几档漏一处就是用户看得见的分叉（`go-lessons.md` 第 178 条"值 → 文本的档位还在漏"）。
//
// 与 `internal/store/pystr.go` **同一口径**（本仓库有十几处同名实现，是 `DECISIONS` D36 的
// 待收敛清单；本层不 import `internal/cli`，因为依赖方向是 cli → ui，反向就是包环）。

// pyStr 复刻内建 `str(value)`（dict/list 里的字符串不带引号）。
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
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return pyjson.FormatRepr(item)
	case json.Number:
		return item.String()
	case []any:
		parts := make([]string, 0, len(item))
		for _, elem := range item {
			parts = append(parts, pyRepr(elem))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *pyjson.Object:
		if item == nil {
			return "None"
		}
		parts := make([]string, 0, item.Len())
		for _, field := range item.Fields() {
			parts = append(parts, pyRepr(field.Key)+": "+pyRepr(field.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		obj := pyjson.NewObject()
		for key, val := range item {
			obj.Set(key, val)
		}
		return pyStr(obj)
	default:
		// 未知类型不会出现（payload 只来自 JSON）—— 响亮一点，别静默成空串。
		return "<" + fmt.Sprintf("%v", value) + ">"
	}
}

// pyRepr 复刻内建 `repr(value)`（dict / list 里的字符串带单引号）。
func pyRepr(value any) string {
	if text, ok := value.(string); ok {
		quoted := strings.ReplaceAll(text, `\`, `\\`)
		quoted = strings.ReplaceAll(quoted, `'`, `\'`)
		return "'" + quoted + "'"
	}
	if list, ok := value.([]any); ok {
		parts := make([]string, 0, len(list))
		for _, item := range list {
			parts = append(parts, pyRepr(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return pyStr(value)
}

// pyTruthy 复刻 Python 的真值测试（`if ok:` / `x or default` 那一族）。
//
// 三档容易写错的：`0.0` 假、`nan` **真**、空 dict/空 list 假。
func pyTruthy(value any) bool {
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
		number, err := item.Float64()
		return err != nil || number != 0
	case []any:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item != nil && item.Len() > 0
	default:
		return true
	}
}

// pyGet 复刻 `dict.get(key)`（缺键 → nil = Python 的 `None`）。
func pyGet(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

// pyIntOr 复刻 `int(value or 0)`：`None` / 空串 / `False` / `0` 都走默认值，
// 其余按 Python 的 `int()` 语义转（浮点**截断**、字符串允许前后空白与正负号）。
//
// 转换失败**不 panic**：这一层是"把已经发生的事说出来"，说出不来就打默认值
// （参考实现会抛 `ValueError`，那条路由金标的 `<EXC>` 档钉 —— 见 `usage_text` 用例）。
func pyIntOr(value any, fallback int) (int, bool) {
	if !pyTruthy(value) {
		return fallback, true
	}
	switch item := value.(type) {
	case int:
		return item, true
	case int64:
		return int(item), true
	case float64:
		if math.IsNaN(item) || math.IsInf(item, 0) {
			return 0, false
		}
		return int(item), true
	case bool:
		if item {
			return 1, true
		}
		return 0, true
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number), true
		}
		if number, err := item.Float64(); err == nil {
			return int(number), true
		}
		return 0, false
	case string:
		number, err := strconv.ParseInt(strings.TrimSpace(item), 10, 64)
		if err != nil {
			return 0, false
		}
		return int(number), true
	default:
		return 0, false
	}
}

// pyTrimSpace 复刻 `str.strip()`（Python 的空白集合比 Go 的 `TrimSpace` 宽：
// `\x1c`–`\x1f` 与 `\x85` 都算空白 —— 审批问答那条 `.strip().lower()` 是契约）。
func pyTrimSpace(text string) string {
	return strings.TrimFunc(text, func(r rune) bool {
		if r <= 0x7f {
			switch r {
			case ' ', '\t', '\n', '\v', '\f', '\r', 0x1c, 0x1d, 0x1e, 0x1f:
				return true
			}
			return false
		}
		return pyIsSpace(r)
	})
}

// pyIsSpace 是 Python `str.isspace()` 认可的非 ASCII 空白（`\x85`、U+00A0、U+2000–U+200A…）。
func pyIsSpace(r rune) bool {
	switch r {
	case 0x85, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// pyLower 复刻 `str.lower()` 在**问答归一**里的那一档。
//
// ⚠ 不是 `strings.ToLower`：Python 的 `str.lower()` 是**逐字符**的（`İ` → `i̇` 两个码点），
// 而 Go 的 `strings.ToLower` 用的是全串映射（`İ` → `i`）。审批答案只有 `y/n/d/c/e/s`
// 与 `stop`/`close`/`continue` 这些 ASCII，但**归一这一步是契约**（用户可能手抖打全角空格），
// 所以这里按"只对 ASCII 大写做映射"实现，与参考实现的可见行为一致且不做多余的 Unicode 魔法。
func pyLower(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, text)
}
