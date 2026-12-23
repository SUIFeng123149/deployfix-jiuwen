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

// 这一份是**极小的 Python 语义助手**（路径词法 / 版本号正则 / 假值表）。
//
// 规矩（§10.4 第 198 条）：这些助手**不是判据**，它们只是"把参考实现那一行的写法
// 搬到 Go 里"所需要的胶水；判据永远只有一份实现（路径词法走 `internal/hostpath`，
// 浮点文本走 `internal/pyjson.FormatRepr`，产物命名走 `internal/artifacts`）。

// ── 路径词法（**收口在 `internal/hostpath`，本层不另写一套**）──────────────

func hostpathAsPosix(path string) string { return hostpath.AsPosix(path) }
func hostpathParent(path string) string  { return hostpath.Parent(path) }
func hostpathName(path string) string    { return hostpath.Name(path) }
func concatPath(base string, part string) string {
	return hostpath.Concat(base, part)
}

// ── 版本号正则（**两条，口径不同，别合并**）────────────────────────────────
//
// 参考实现里有两条**不同**的版本号取法（都在 `_version_from_zip` 里，前后呼应）：
//
//	findall(r"\d+\.\d+(?:\.\d+)*", stdout + stderr)  → **取最后一个**（matches[-1]）
//	search(r"(\d+\.\d+(?:\.\d+)*)", artifact_zip.name) → **取第一个**
//
// 合并成一条会静默改变语义（v0.56.43 的"版本号正则取最后一个"就是这条判据）。

// versionPattern 是 `\d+\.\d+(?:\.\d+)*`。
//
// **登记在案（有意差异）**：Python 的 `\d` 是 Unicode 的 Nd 类别（`re.findall(r"\d+", "０")`
// 会命中），Go 的 `[0-9]` 是 ASCII。这里刻意用 ASCII —— 版本号的来源是
// `artifacts.ArtifactName`（`f"{major}.{minor}.{patch}"`，恒 ASCII），
// 而"照抄 Unicode `\d`"要连 `int()` 的 Unicode 十进制一起复刻（Go 没有 `int("０")`）。
// 这条差异由 `go-lessons.md` 第 10 / 14 条同族，断言在
// `TestVersionRegexIsASCIIOnPurpose`（真机验收 `acceptance/45` 也各跑一条）。
var versionPattern = regexp.MustCompile(`[0-9]+\.[0-9]+(?:\.[0-9]+)*`)

// VersionMatchesAll 复刻 `re.findall(r"\d+\.\d+(?:\.\d+)*", text)`。
func VersionMatchesAll(text string) []string { return versionPattern.FindAllString(text, -1) }

// VersionMatchesLast 复刻 `matches[-1] if matches else ""`（**取最后一个**）。
func VersionMatchesLast(text string) string {
	matches := VersionMatchesAll(text)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1]
}

// VersionMatchesFirst 复刻 `re.search(r"(\d+\.\d+(?:\.\d+)*)", text).group(1)`（**取第一个**）。
func VersionMatchesFirst(text string) string {
	found := versionPattern.FindString(text)
	return found
}

// ── `_version_key`（`bundled_engine_zip` 的排序键）──────────────────────────

// versionKeyNumbers 复刻 `tuple(int(n) for n in re.findall(r"\d+", stem)) or (0,)`。
//
// **`or (0,)` 那一档必须留着**：没有数字的包名（`deployfix-engine.zip`）得到的是
// `(0,)` 而不是空元组 —— 空元组会让它在 `max` 里**赢过** `(0,)` 的包（Python 里
// `() < (0,)`），而参考实现刻意让它输（老名字只是兜底）。
func versionKeyNumbers(stem string) []int {
	matches := regexp.MustCompile(`[0-9]+`).FindAllString(stem, -1)
	if len(matches) == 0 {
		return []int{0}
	}
	out := make([]int, 0, len(matches))
	for _, item := range matches {
		value, err := strconv.Atoi(item)
		if err != nil {
			// 超长数字串（Python 是任意精度）：退化成 0 而不是 panic —— 这条由
			// 金标里"版本号都是正常量级"覆盖，极端值不在契约内。
			value = 0
		}
		out = append(out, value)
	}
	return out
}

// compareVersionKey 复刻 Python 元组比较（**先逐元素，再比长度**：`(1,2) < (1,2,0)`）。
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

// maxByVersionKey 复刻 `max(found, key=lambda p: (_version_key(p), p.name))`。
//
// **Python 的 `max` 取第一个最大元**（不是最后一个）—— 所以比较必须是**严格大于**
// 才替换（`>` 而不是 `>=`），否则同版本的两个包会取到**不同的**那一个。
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

// pyTruthy 复刻 `if value:`（`""` / `0` / `None` / `[]` / `{}` 为假）。
//
// **`json.Number` 那一档必须单列**（§10.4 第 1 条「漏一档 = 静默失效」，同族第 8 次）：
// 金标里的数字是**字面量**（`pyjson` 保精度解析成 `json.Number`），漏了这一档
// `pyTruthy(json.Number("1"))` 会落到最后的 `return true`（碰巧对），
// 而 `pyTruthy(json.Number("0"))` 会给 `true`（**错**：Python 里 `0` 是假）。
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

// pyStr 复刻 `str(value or "")`：非字符串的标量按 Python 的 `str()` 折成文本。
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

// pyInt 复刻 `int(value or 0)`（`None` / 非数值都当 0）。
//
// **`json.Number` 那一档必须单列**（同上）：金标里的 `42` 与 `10485760` 都是
// `json.Number`，漏了这一档会让 `file_count` / `size_bytes` **静默变成 0**
// （实测抓到过：`EstimatedSize` 整项消失、结果 dict 的 `files` 变 0）。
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

// pySizeMB 复刻 `bytes / 1048576` 之后 `round(x, 1)`。
func pySizeMB(size int64) float64 {
	return roundHalfEven(float64(size)/1048576.0, 1)
}

// roundHalfEven 复刻 Python `round(x, ndigits)`（**半偶舍入**）。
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

// runeLength 复刻 `len(text)` 里的**字符**数（Go 的 `len` 是字节）。
func runeLength(text string) int { return utf8.RuneCountInString(text) }
