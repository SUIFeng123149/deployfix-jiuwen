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

func Root() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("golden: 无法定位源码路径")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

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

type AllowedDifferences map[string]Diff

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

func Sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func Find(items []any, key, want string) *pyjson.Object {
	for _, item := range items {
		obj := Obj(item)
		if obj != nil && Str(obj, key) == want {
			return obj
		}
	}
	return nil
}
