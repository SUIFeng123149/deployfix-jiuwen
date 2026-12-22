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

// 这一份是**极小的 Python 语义助手**（别在这里堆判据）。
//
// 判据一概不在这里：平台词表在 `internal/artifacts`、路径词法在 `internal/hostpath`、
// 数据目录在 `internal/config`、子进程在 `internal/proc`。

// sha256Hex 算字节的 sha256（`install.json` 的逐文件摘要用它）。
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// objOf 取保序对象（不是对象 → nil）。
func objOf(value any) *pyjson.Object {
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	return obj
}

// mustGet 取字段原值（缺失 → nil）。
func mustGet(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

// pyStr 复刻 `obj.get(key) or ""` 的**文本**那半边（数字 / null 都算空串）。
func pyStr(obj *pyjson.Object, key string) string { return pyStrOf(mustGet(obj, key)) }

// pyStrOf 复刻 `str(x) if x else ""` —— 只认字符串，其余一律空串
// （参考实现这几处的值本来就是字符串或 None）。
func pyStrOf(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// envOr 复刻 `os.environ.get(k) or fallback`（空串也走 fallback）。
func envOr(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// headStrings 复刻 `items[:n]`（n 大于长度时原样返回）。
func headStrings(items []string, limit int) []string {
	if limit >= 0 && len(items) > limit {
		return items[:limit]
	}
	return items
}

// pyListRepr 复刻 `repr(list[str])`（`f"…{changed[:3]}…"` 会把它印给用户看）。
//
// Python 的 `repr` 规则（只实现本层会用到的这一档）：默认单引号；字符串里**有单引号
// 而没有双引号**时改用双引号；反斜杠与所用引号字符转义。§10.4 第 173 条：
// "值 → 文本"要显式分档 —— 容器的 repr 是最容易悄悄变形的那一档。
func pyListRepr(items []string) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, pyStrRepr(item))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// pyStrRepr 复刻 `repr(str)` 的常用子集。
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

// crlf 复刻 `write_text(..., newline="\r\n")` 的换行翻译
// （Python 把每个 `\n` 翻成 `\r\n`；我们的模板里只有 `\n`）。
func crlf(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }

// zipPathIllegal 复刻 `Path(info.filename).is_absolute() or ".." in Path(...).parts`。
//
// **按 posix 语义判**（金标在 Linux 上生成）：只有 `/` 开头算绝对；
// 路径按 `/` 切分后任一段是 `..` 即非法。**不用 `filepath.IsAbs`** ——
// 它在 Windows 上对 `/x` 回 false，会让同一条用例在两平台上给出两个结论
// （§10.4 第 123 条：路径进契约时两侧必须同形）。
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

// installedVersionPattern 复刻 `re.findall(r"\d+\.\d+(?:\.\d+)*", output)`。
//
// Go 的 `regexp` **没有** `(?:…)` 非捕获组（它要用 `(…)`），语义在这里完全一样
// —— 只用于 FindAllString，不涉分组。
const installedVersionPattern = `\d+\.\d+(\.\d+)*`

// sortStrings 复刻 `sorted(list[str])`（字典序；Go 的 `sort.Strings` 就是按字节比）。
func sortStrings(items []string) { sort.Strings(items) }

// pyOr 复刻 `a or b` —— **Python 的假值表**（§10.4 第 158 / 173 条那一族：
// "值 → 文本 / 值 → 默认值"必须显式分档，漏一档就是静默变形）。
//
// 与 `envOr` 的分工：`envOr` 只管字符串（环境变量那一族），这里管**任意 JSON 值**
// （清单里可能是 null / 数字 / 空表）。
func pyOr(value any, fallback any) any {
	if isFalsy(value) {
		return fallback
	}
	return value
}

// isFalsy 复刻 Python 的假值判定（只覆盖 JSON 会出现的那些类型）。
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
