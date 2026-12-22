package connections

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
)

// Keychain 是这一层用到的凭据库操作（生产 = `internal/secrets` 的 keychain 半边）。
type Keychain interface {
	// Backend 当前机器的凭据后端（**不抛异常**，取不到就如实说不可用）。
	Backend() secrets.Backend
	// GetRef 按引用取真值（没有 → `("", false)`）。
	GetRef(ref string) (string, bool)
	// SetSecret 把秘密写进 OS 凭据库。
	SetSecret(account, secret, service string) error
	// PurgeRef 按引用删掉真值。
	PurgeRef(ref string) bool
}

// systemKeychain 生产实现（`secrets.RuntimeKeychain()` + `secrets.CurrentPlatform()`）。
//
// v0.56.177：从 `SystemKeychain()` 换成 `RuntimeKeychain()` —— 后者带回 `Which`（+Windows 的
// `Frozen`/`Program`）。老的那一份 `Which` 是 nil ⇒ Linux 上 `Backend()` 一律误报
// 「libsecret 不可用」，用户明明装了 `secret-tool` 也用不了密码目标（`docs` 里登记过的缺口）。
type systemKeychain struct{}

func (systemKeychain) Backend() secrets.Backend {
	return secrets.RuntimeKeychain().Backend(secrets.CurrentPlatform())
}

func (systemKeychain) GetRef(ref string) (string, bool) {
	return secrets.RuntimeKeychain().GetRef(ref, secrets.CurrentPlatform())
}

func (systemKeychain) SetSecret(account, secret, service string) error {
	_, err := secrets.RuntimeKeychain().SetSecret(account, secret, service, secrets.CurrentPlatform())
	return err
}

func (systemKeychain) PurgeRef(ref string) bool {
	return secrets.RuntimeKeychain().PurgeRef(ref, secrets.CurrentPlatform())
}

// SystemKeychain 生产用凭据库。
func SystemKeychain() Keychain { return systemKeychain{} }

// defaultAppDir `$DEPLOYFIX_HOME` 或 `~/.deployfix`（与 Python 的 `config.APP_DIR` 同口径）。
func defaultAppDir() string {
	if override := os.Getenv("DEPLOYFIX_HOME"); override != "" {
		return expandUser(override)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".deployfix"
	}
	return filepath.Join(home, ".deployfix")
}

// environMap 把 `os.Environ()` 折成 map（Python 的 `dict(os.environ)`）。
func environMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if name, value, found := strings.Cut(item, "="); found {
			out[name] = value
		}
	}
	return out
}

// expandUser 等价 `pathlib.Path(...).expanduser()` 的 `~` 形态（`~user` 不支持，同 `internal/remote`）。
func expandUser(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil && home != "" {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
		}
	}
	return path
}

// decodeObject 读一个 JSON 对象（保序；不是对象 → 报错）。
func decodeObject(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("Expecting value: line 1 column 1 (char 0)")
	}
	value, err := pyjson.Decode(raw)
	if err != nil {
		return nil, err
	}
	object, ok := value.(*pyjson.Object)
	if !ok {
		return nil, fmt.Errorf("注册表顶层不是对象")
	}
	return objectToMap(object), nil
}

// objectToMap 保序对象 → 普通 map（注册表是"字段表"，键序不影响语义）。
func objectToMap(object *pyjson.Object) map[string]any {
	out := map[string]any{}
	for _, field := range object.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

// ── Python 语义的小工具 ──────────────────────────────────────────────────────

// truthy 等价 Python 的 `bool(x)`（空串/0/空容器/None 都是假值）。
func truthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		text := item.String()
		return text != "" && text != "0" && text != "0.0"
	case float64:
		return item != 0
	case int:
		return item != 0
	case int64:
		return item != 0
	case []any:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	default:
		return true
	}
}

// asString 等价 `str(x or "")`（None/假值 → 空串；数字按 Python 的 `str()`）。
func asString(value any) string {
	if !truthy(value) {
		return ""
	}
	switch item := value.(type) {
	case string:
		return item
	case json.Number:
		return item.String()
	case bool:
		return "True"
	case float64:
		return pyjson.FormatFloat(item)
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	default:
		return fmt.Sprint(item)
	}
}

// asInt 等价 `int(x or 0)`：字符串按十进制解析（解析不了 → 报错，与参考实现一致）。
func asInt(value any) (int, error) {
	if !truthy(value) {
		return 0, nil
	}
	switch item := value.(type) {
	case json.Number:
		parsed, err := strconv.ParseFloat(item.String(), 64)
		if err != nil {
			return 0, fmt.Errorf("invalid literal for int() with base 10: '%s'", item.String())
		}
		return int(parsed), nil
	case float64:
		return int(item), nil
	case int:
		return item, nil
	case int64:
		return int(item), nil
	case bool:
		if item {
			return 1, nil
		}
		return 0, nil
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(item), 64)
		if err != nil {
			return 0, fmt.Errorf("invalid literal for int() with base 10: '%s'", item)
		}
		return int(parsed), nil
	default:
		return 0, fmt.Errorf("int() argument must be a string or a number")
	}
}

// asMap 等价 `dict(x or {})`（不是映射 → 空表）。
func asMap(value any) map[string]any {
	switch item := value.(type) {
	case map[string]any:
		return item
	case *pyjson.Object:
		return objectToMap(item)
	}
	return map[string]any{}
}

// asMapList 等价 `x or []` 里的"映射列表"（非映射行丢掉，与参考实现一致）。
func asMapList(value any) []map[string]any {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if mapped, ok := item.(map[string]any); ok {
			out = append(out, mapped)
			continue
		}
		if object, ok := item.(*pyjson.Object); ok {
			out = append(out, objectToMap(object))
		}
	}
	return out
}

// asStringList 等价 `[str(t) for t in (x or [])]`。
func asStringList(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, asString(item))
	}
	return out
}

// isAlnum 等价 Python 的 `str.isalnum()`（**Unicode** 语义：中文算字母数字）。
func isAlnum(char rune) bool {
	return unicode.IsLetter(char) || unicode.IsDigit(char) || unicode.IsNumber(char)
}

// copyMap 复制一层映射（对应 `dict(x)`；nil → 空表）。
func copyMap(source map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range source {
		out[key] = value
	}
	return out
}

func itoa(value int) string { return strconv.Itoa(value) }

// asObject 把 JSON 对象原样留住（**保序** —— `last_probe` 的键序是写盘字节契约的一部分）。
func asObject(value any) *pyjson.Object {
	switch item := value.(type) {
	case *pyjson.Object:
		return item
	case map[string]any:
		fields := make([]pyjson.Field, 0, len(item))
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			fields = append(fields, pyjson.F(key, item[key]))
		}
		return pyjson.NewObjectFrom(fields...)
	}
	return pyjson.NewObject()
}
