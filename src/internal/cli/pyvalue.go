package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/store"
)

// ── 取值 / Python 词法（只在"用户看得见的那一层"用）──────────────────────────
//
// 这一层要把 Python 的 `str()` / `repr()` 忠实搬到 Go，因为参考实现**直接把它们打进表格**
// （`config list` 的"默认值"列就是 `str(item["default"])[:22]`）。
//
// ⚠ 一处**如实登记的差异**：`internal/settings.pystr` 只处理到 `[]any`（map 落到 `fmt.Sprint`），
// 而这里必须处理 `map`/保序对象（`llm.providers` 的默认值就是 `[{...}]`）。
// 另外 Go 侧的 `map[string]any` **没有插入顺序**（`BurntSushi/toml` 解出来就是 map），
// 所以 dict 的键序只能**排序**（确定但未必与 Python 相同）—— 这条差异是
// `config list` 未能对平金标的原因，已登记在 `notYet` 与 `docs_section.md`。

// pyStr 复刻 Python 的 `str(value)`（容器走 repr）。
func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case bool:
		if item {
			return "True"
		}
		return "False"
	case string:
		return item
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return formatPyFloat(item)
	case json.Number:
		return item.String()
	case []any:
		parts := make([]string, 0, len(item))
		for _, entry := range item {
			parts = append(parts, pyRepr(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any, *pyjson.Object:
		return pyRepr(item)
	}
	return fmt.Sprint(value)
}

// pyStrOr 复刻 `str(x or "—")`：None/0/""/空容器 都算假 → `—`。
func pyStrOr(value any, fallback string) string {
	if !truthy(value) {
		return fallback
	}
	return pyStr(value)
}

// pyRepr 复刻 Python 的 `repr(value)`。
func pyRepr(value any) string {
	switch item := value.(type) {
	case string:
		return pytext.Repr(item)
	case *pyjson.Object:
		parts := make([]string, 0, item.Len())
		for _, field := range item.Fields() {
			parts = append(parts, pyRepr(field.Key)+": "+pyRepr(field.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, pyRepr(key)+": "+pyRepr(item[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return pyStr(value)
	}
}

// formatPyFloat 复刻 Python `str(float)`（= `repr(float)`：最短往返 + 阈值 16 + 小写 `nan`/`inf`）。
//
// P3 第九块：**收敛到共享原语** `pyjson.FormatRepr`。这里原来自己写了两档，两档都错：
//   - 非有限值：`strconv.FormatFloat(v, 'g', -1, 64)` 给的是 Go 的 `NaN` / `+Inf` / `-Inf`，
//     而 Python `str(float('nan'))` 是 `nan`；
//   - 有限值：Go `'g'` 档阈值 6，Python `repr` 阈值 16 ⇒ `1700000000.5` 两侧分叉（第 196 条）。
//
// ⚠ 这一处**不是** `cliNotYet["config_list"]` 那 2 行差异的根 —— 那是实测结论（P3 第九块）：
// `config_list` 的两行差异在「默认值」列的 **dict repr**（`[map[api_key:sk-…` vs
// `[{'name': 'api', …`），与浮点无关；把 `config_list` 挪进 `cliCases` 会**当场红**
// （证据：`_scratch/round_p3_9/logs/`，D36/§13.11⑤.6 的那句归因**已被证伪**）。
func formatPyFloat(value float64) string {
	return pyjson.FormatRepr(value)
}

// rowGet 从"两种容器"里按 key 取值（保序对象 / `map[string]any`）。
//
// 两种容器都要认：`internal/store` 交回的是 `*pyjson.Object`，`internal/settings` 交回的是 map
// （§10.4 第 76 条：验收程序与业务层都踩过"只认一种容器 → 静默拿到零值"）。
func rowGet(row any, key string) any {
	value, _ := lookupKey(row, key)
	return value
}

func lookupKey(row any, key string) (any, bool) {
	switch item := row.(type) {
	case *pyjson.Object:
		return item.Get(key)
	case map[string]any:
		value, found := item[key]
		return value, found
	}
	return nil, false
}

// truthy 复刻 Python 的 `bool(x)`。
//
// ⚠ `json.Number` 必须显式处理：金标里的数字一律是 `json.Number`（保精度），
// 落到 `default: return true` 会让 `{"kind": 0}` 里的 `0` 被当成"有个值"
// （§10.4 第 64 条；同族第 11 / 135 条）。
func truthy(value any) bool {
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
		if integer, err := item.Int64(); err == nil {
			return integer != 0
		}
		if number, err := item.Float64(); err == nil {
			return number != 0
		}
		return item.String() != "" && item.String() != "0"
	case []any:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item.Len() > 0
	}
	return true
}

// asList 把"列表形状"的两种容器摊成 `[]any`（其余 → nil）。
func asList(value any) []any {
	switch item := value.(type) {
	case nil:
		return nil
	case []any:
		return item
	case []string:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case []*pyjson.Object:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case []map[string]any:
		// `[[llm.providers]]` 经 TOML 解析出来是 `[]map[string]any`（不是 `[]any`）——
		// 少这一支会让「当前值」整列变成空（实测：表格宽度从 80 掉到 71，金标当场红）。
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	}
	return nil
}

// joinAny 复刻 `"、".join(...)` / `" · ".join(...)`（元素按 `str()`）。
func joinAny(items []any, separator string) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, pyStr(item))
	}
	return strings.Join(parts, separator)
}

// durationText 复刻 `SessionStore.duration_text`（复用 `internal/store` 的那一份）。
func durationText(createdAt, updatedAt any) string { return store.DurationText(createdAt, updatedAt) }

// tokensText 复刻 `cli/main.py::_tokens_text`：
// `'{"prompt_tokens":N,"completion_tokens":M}'` → `12.3k`；无数据 → `—`。
func tokensText(raw any) string {
	text, ok := raw.(string)
	if !ok || text == "" {
		return "—"
	}
	decoded, err := pyjson.Decode([]byte(text))
	if err != nil {
		return "—"
	}
	prompt := intNumber(rowGet(decoded, "prompt_tokens"))
	completion := intNumber(rowGet(decoded, "completion_tokens"))
	total := prompt + completion
	if total <= 0 {
		return "—"
	}
	if total >= 1000 {
		return strconv.FormatFloat(float64(total)/1000.0, 'f', 1, 64) + "k"
	}
	return strconv.Itoa(total)
}

func intNumber(value any) int {
	switch item := value.(type) {
	case json.Number:
		if integer, err := item.Int64(); err == nil {
			return int(integer)
		}
		if number, err := item.Float64(); err == nil {
			return int(number)
		}
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	}
	return 0
}

// objectOfMap 把 `config.LoadConfig()` 给的 `map[string]any` 折成**保序对象**
// （`*pyjson.Object`）。
//
// 为什么需要它（第十二批 · S2 轨新加）：`internal/release` 的配置读面收的是
// `*pyjson.Object`（`ManifestURL` / `IsEnabled` / `CheckUpdate` —— 它们的
// `pyObj(config, "update")` 按对象取嵌套段），而 CLI 这一层从 `Deps.LoadConfig` 拿到的是
// `map[string]any`。这是**数据适配**，不是第二实现：判断（哪些键、什么语义）仍然只在
// `internal/release` 里。
//
// ⚠ **键序会丢**（Go 的 map 没有插入序）：这里只服务 `[update]` 段的**读**，
// 没有任何用户可见输出按这个对象的键序走；`--json` 那几档序列化的是
// `UpdateInfo.ToDict()` / `UpdateApplyResult.ToDict()`（判据层给的保序对象）。
func objectOfMap(table map[string]any) *pyjson.Object {
	obj := pyjson.NewObject()
	for key, value := range table {
		obj.Set(key, objectValueOf(value))
	}
	return obj
}

// objectValueOf 递归折嵌套的 map / list（其余原样）。
func objectValueOf(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return objectOfMap(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, objectValueOf(item))
		}
		return out
	}
	return value
}
