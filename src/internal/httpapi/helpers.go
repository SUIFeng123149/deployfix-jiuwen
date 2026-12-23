package httpapi

// 本文件是 httpapi 内部的一小组"Python 语义"助手。
//
// 它们都只服务一件事：**别让 Go 的惯用法在边界上悄悄改口径**（§10.4 第 127 / 135 / 148 条：
// `or` 的假值语义、`json.Number` 漏一档、"值 → 文本"要显式分档）。所以每个助手都只做
// 一档转换、并写明它对应参考实现里的哪一句。

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"

	"deployfix/src/internal/pyjson"
)

// mkdirAllPrivate 建目录（0700）—— 私钥目录不能人人可读。
func mkdirAllPrivate(path string) error {
	return os.MkdirAll(path, 0o700)
}

// writeFilePrivate 落一个只有本人可读的文件（0600）；随后 `secrets.EnsurePrivateKey`
// 会按 OpenSSH 的口径复查一遍（Windows 上那是 ACL，不是 mode）。
func writeFilePrivate(path, text string) error {
	return os.WriteFile(path, []byte(text), 0o600)
}

// defaultGetenv 生产用闸门读取（`os.Getenv`）。
func defaultGetenv(name string) string { return os.Getenv(name) }

// asIntValue 把"来自 JSON 的数字"折成 int（`json.Number` / `int` / `int64` / `float64` 四档）。
//
// **四档都要认**：`pyjson.Decode` 为保精度把数字一律解成 `json.Number`，漏一档的表现是
// **静默不生效**（§10.4 第 135 条），不是编译错。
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

// parseIntText 复刻 Python 的 `int(text)`（只认十进制整数字面量；其余 → `(0, false)`）。
func parseIntText(text string) (int, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0, false
	}
	return value, true
}

// itoa 十进制文本（SSE 的 `id:` 行用）。
func itoa(value int) string { return strconv.Itoa(value) }

// pyStrOr 对应参考实现里到处都是的 `str(body.get("x") or "")`（**含 `or` 的假值语义**）：
// `None` / `""` / `0` / `False` / 空容器 → `""`，其余按 Python `str()` 的口径出文本。
//
// 为什么不能直接 `fmt.Sprint`：`True`（Python）与 `true`（Go）、`2.0`（Python）与 `2`（Go）
// 是两档不同的文本，而它们会进 400 的判定（`"2.0".isdigit()` 是 False）。§10.4 第 148 条。
func pyStrOr(value any) string {
	if isPyFalsy(value) {
		return ""
	}
	return pyStr(value)
}

// isPyFalsy 复刻 `if not x` 的那一档（**含 `json.Number`**，第 64 / 127 条）。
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

// pyStr 复刻 Python 的 `str(value)`（只用得上标量与列表/字典的少量分支）。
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

// pythonFloatText 复刻 Python 的浮点转文本（整数值的浮点带 `.0`）。
//
// P3 第九块：**收敛到共享原语** `pyjson.FormatRepr`（= Python `str(float)` == `repr(float)`）。
// 这里原先自己写了一遍 `'g'` 档：阈值是 Go 的 6（Python 是 16），非有限值退化成
// `NaN` / `+Inf`（Python 是 `nan` / `inf`）—— 两个都错（`go-lessons.md` 第 196 / 198 条）。
// 保留这个名字是因为它是本包的**调用点标签**（守卫按它点名），实现只有一行委托。
func pythonFloatText(value float64) string {
	return pyjson.FormatRepr(value)
}

// pyRepr 是 `repr(x)` 的窄口径（字符串加单引号 —— 与 Python 一致）。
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

// hasWhitespace 对应 `any(ch.isspace() for ch in text)`（**Unicode 语义**，与 Python 一致）。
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

// errorTypeName 复刻 `f"{type(exc).__name__}: {exc}"` 里那个类型名（金标里被掩成 `<ERR>` 的
// 那一半）。Go 的错误类型名与 Python 的异常类名天然不同 —— 所以只保证**稳定**，
// 能自己报名字的（`PyTypeName()`）优先。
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
