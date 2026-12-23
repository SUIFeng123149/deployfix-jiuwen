package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"deployfix/src/internal/pyjson"
)

// ── CIM 与 Python 语义的小工具 ────────────────────────────────────────────────

// parseCIMItems 解析 `Get-CimInstance … | ConvertTo-Json -Compress` 的输出：
// 单个对象（只有一条进程时 PowerShell 不套数组）与数组都认；**空输出按 `[]` 处理**
// （Python 侧写的是 `json.loads(proc.stdout or "[]")`，金标 `empty_output` 钉住"空 = 没有"）。
func parseCIMItems(text string) ([]map[string]any, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		trimmed = "[]"
	}
	decoded, err := pyjson.Decode([]byte(trimmed))
	if err != nil {
		return nil, err
	}
	switch value := decoded.(type) {
	case []any:
		out := make([]map[string]any, 0, len(value))
		for _, item := range value {
			out = append(out, asMap(item))
		}
		return out, nil
	case *pyjson.Object:
		return []map[string]any{asMap(value)}, nil
	}
	return nil, fmt.Errorf("CIM 输出既不是对象也不是数组")
}

// asMap 把保序对象/普通映射折成 `map[string]any`（别的类型 → 空表）。
func asMap(value any) map[string]any {
	switch item := value.(type) {
	case map[string]any:
		return item
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return map[string]any{}
}

// asString 等价 Python 的 `str(x or "")`（None/假值 → 空串；数字按 Python 的 `str()`）。
func asString(value any) string {
	switch item := value.(type) {
	case nil:
		return ""
	case string:
		return item
	case bool:
		if !item {
			return ""
		}
		return "True"
	case json.Number:
		return item.String()
	case float64:
		return pyjson.FormatFloat(item)
	case int:
		return fmt.Sprintf("%d", item)
	default:
		return fmt.Sprint(item)
	}
}

// errorKind 给"调用本身失败"配一个类型名（对应 Python 的 `type(exc).__name__`）。
//
// 金标把这一段掩成 `<ERR>`（两侧的异常体系不同），所以这里只要**稳定**即可。
func errorKind(err error) string {
	if err == nil {
		return "error"
	}
	if pathErr, ok := err.(*os.PathError); ok {
		_ = pathErr
		return "OSError"
	}
	return fmt.Sprintf("%T", err)
}
