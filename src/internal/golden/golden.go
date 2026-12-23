// Package golden 是**跨语言金标**的公共装载层：读 `testdata/golden/<area>/{cases,expected}.json`
// 与"允许不一样"清单（`allowed_differences.json`）。
//
// 设计意图（prompt.md §3 阶段二）：契约先变成**数据**，再让两侧实现去对齐 —— 数据是唯一真源；
// 差异要么修实现，要么显式登记进清单（附理由），不许静默放过。
//
// 一律用保序解析（`pyjson`）：金标里既有"帧的字段顺序"这种契约，也有大整数（float64 会丢精度）。
package golden

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"deployfix/src/internal/pyjson"
)

// Root 返回仓库根（按本文件位置推：internal/golden/golden.go → ../..）。
func Root() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("golden: 无法定位源码路径")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// Dir 返回某个契约域的金标目录。
func Dir(area string) string {
	return filepath.Join(Root(), "testdata", "golden", area)
}

// Load 读 cases.json 与 expected.json（都是保序对象；数字保留字面量）。
func Load(area string) (cases *pyjson.Object, expected *pyjson.Object, err error) {
	read := func(name string) (*pyjson.Object, error) {
		data, err := os.ReadFile(filepath.Join(Dir(area), name))
		if err != nil {
			if name == "expected.json" {
				return nil, fmt.Errorf("读 expected.json 失败（先跑参考侧 regen）: %w", err)
			}
			return nil, err
		}
		obj, err := pyjson.DecodeObject(data)
		if err != nil {
			return nil, fmt.Errorf("解析 %s/%s: %w", area, name, err)
		}
		return obj, nil
	}
	if cases, err = read("cases.json"); err != nil {
		return nil, nil, err
	}
	if expected, err = read("expected.json"); err != nil {
		return nil, nil, err
	}
	return cases, expected, nil
}

// Diff 描述一处被批准的差异（Go 侧的结果 + 理由）。
type Diff struct {
	GoResult string `json:"go_result"`
	Reason   string `json:"reason"`
}

// AllowedDifferences 是"允许不一样"清单：case id → 理由。清单外的一切差异都算 bug。
type AllowedDifferences map[string]Diff

// LoadAllowed 读 area 的 allowed_differences.json（不存在 → 空表）。
func LoadAllowed(area string) (AllowedDifferences, error) {
	data, err := os.ReadFile(filepath.Join(Dir(area), "allowed_differences.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return AllowedDifferences{}, nil
		}
		return nil, err
	}
	var out AllowedDifferences
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", filepath.Join(area, "allowed_differences.json"), err)
	}
	return out, nil
}

// Arr 取数组字段（缺失 → nil）。
func Arr(obj *pyjson.Object, key string) []any {
	if v, ok := obj.Get(key); ok {
		if arr, ok := v.([]any); ok {
			return arr
		}
	}
	return nil
}

// Obj 取对象字段。
func Obj(v any) *pyjson.Object {
	if obj, ok := v.(*pyjson.Object); ok {
		return obj
	}
	return nil
}

// Str 取字符串字段（缺失 → 空串）。
func Str(obj *pyjson.Object, key string) string {
	if v, ok := obj.Get(key); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// Bool 取布尔字段。
func Bool(obj *pyjson.Object, key string) bool {
	if v, ok := obj.Get(key); ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return false
}

// Value 取字段原值。
func Value(obj *pyjson.Object, key string) any {
	v, _ := obj.Get(key)
	return v
}

// Has 判断字段是否存在（用于区分"没写"与"写了空串/null"）。
func Has(obj *pyjson.Object, key string) bool {
	_, ok := obj.Get(key)
	return ok
}

// Int 取整数字段（json.Number / int / int64 / float64 都认；缺失 → 0）。
func Int(obj *pyjson.Object, key string) int64 {
	switch v := Value(obj, key).(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
	case int:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(v)
	}
	return 0
}

// StrList 取字符串数组字段。
func StrList(obj *pyjson.Object, key string) []string {
	items, _ := Value(obj, key).([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Sha256Hex 返回字节的 sha256 十六进制（金标里用于"逐字节一致"的快速断言）。
func Sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Find 在数组里按键取一条记录（找不到 → nil）。
func Find(items []any, key, want string) *pyjson.Object {
	for _, item := range items {
		obj := Obj(item)
		if obj != nil && Str(obj, key) == want {
			return obj
		}
	}
	return nil
}
