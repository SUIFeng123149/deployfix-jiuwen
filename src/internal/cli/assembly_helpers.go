package cli

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"deployfix/src/internal/hostpath"
)

// ── 第十一批 · H 轨共用的小工具 ──────────────────────────────────────────────
//
// 这一批新接的命令体大量要对"判据层交回的保序对象"取值（`eval` 的聚合结果、
// `connections` 的能力矩阵、`winservice` 的描述表），所以取值/换算的小工具收在这里
// **一处**（与 `internal/connections` / `internal/cli/pyvalue.go` 的同名助手同口径；
// 不许每个 `run_*.go` 各抄一份 —— `docs/dev/go-architecture.md` §10.4 第 42 条同族）。

// hostJoin 复刻 `Path(base) / name`（宿主路径拼接）。
func hostJoin(base string, name string) string { return hostpath.Join(base, name) }

// floatOf 复刻 `float(value)`（数字口径；取不到 → 0）。
//
// `json.Number` 必须显式处理：金标里的数字一律是它（保精度），落到 `default` 会静默给 0
// （§10.4 第 64 条的同族 —— 与 `pyvalue.go::intNumber` 一一对应）。
func floatOf(value any) float64 {
	switch item := value.(type) {
	case nil:
		return 0
	case float64:
		return item
	case float32:
		return float64(item)
	case int:
		return float64(item)
	case int64:
		return float64(item)
	case json.Number:
		if parsed, err := item.Float64(); err == nil {
			return parsed
		}
		return 0
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(item), 64)
		if err != nil {
			return 0
		}
		return parsed
	}
	return 0
}

// errorTypeName 复刻 `type(exc).__name__`（`internal/connections` 有一份同口径的实现）。
//
// 能自己报名字的（`PyTypeName()`）优先 —— 那是"注入点把 Python 异常类名带进契约"的既有手法
// （与 `internal/httpapi` 的 `pyTypeNamer`、`internal/folderpick` 的 `goldenOSError` 同一手法）；
// `%T` 永远对不上参考实现的形状。
func errorTypeName(err error) string {
	if err == nil {
		return ""
	}
	if named, ok := err.(interface{ PyTypeName() string }); ok {
		return named.PyTypeName()
	}
	name := fmt.Sprintf("%T", err)
	if index := strings.LastIndex(name, "."); index >= 0 {
		name = name[index+1:]
	}
	return strings.TrimPrefix(name, "*")
}

// orderedText 把一个"保序对象 / map / 标量"取成文本（`str(value)` 的窄口径）。
//
// 命令体的表格列都要它：`internal/*` 交回的值可能是 `*pyjson.Object`（保序）、
// `map[string]any`（设置项那一路）或 `json.Number` —— 少一支就会在表格里打出一片空白
// （§10.4 第 76 条：两种容器都要认）。
func orderedText(value any) string {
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
	}
	return pyStr(value)
}
