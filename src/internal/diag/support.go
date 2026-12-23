package diag

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"deployfix/src/internal/config"
	"deployfix/src/internal/pyjson"
)

// ── 注入点的小工具与 Python 语义 ──────────────────────────────────────────────

func (d Deps) environ() map[string]string {
	if d.Environ == nil {
		return environMap()
	}
	return d.Environ()
}

func (d Deps) now() time.Time {
	if d.Now == nil {
		return time.Now()
	}
	return d.Now()
}

// appDir 应用数据目录：注入的优先；没注入就按环境变量推（生产默认路径）。
func (d Deps) appDir(environ map[string]string) string {
	if d.AppDir != nil {
		return d.AppDir()
	}
	return config.AppDirOf(environ)
}

// configPath 配置文件路径：注入的优先；没注入就按环境变量推（生产默认路径）。
func (d Deps) configPath(environ map[string]string) string {
	if d.ConfigPath != nil {
		return d.ConfigPath()
	}
	return config.ConfigPathOf(environ)
}

func (d Deps) username() string {
	if d.Username != "" {
		return d.Username
	}
	return ""
}

// EnvHint 当前环境的一行提示（写进 meta，便于先判断"是不是环境问题"）。
func (d Deps) EnvHint(environ map[string]string) string {
	home := environ["DEPLOYFIX_HOME"]
	if home == "" {
		home = "(默认 ~/.deployfix)"
	}
	system := d.PlatformSystem
	if system == "" {
		system = "unknown"
	}
	release := d.PlatformRelease
	if release == "" {
		release = "unknown"
	}
	version := d.RuntimeVersion
	if version == "" {
		version = "unknown"
	}
	return fmt.Sprintf("%s %s｜python %s｜DEPLOYFIX_HOME=%s", system, release, version, home)
}

func environMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if name, value, found := strings.Cut(item, "="); found {
			out[name] = value
		}
	}
	return out
}

// isSecretKey 键名里**含**任一敏感词（子串匹配：`access_key_id` 中，`secretary` 也中 —— 照抄）。
func isSecretKey(key string) bool {
	lowered := strings.ToLower(key)
	for _, part := range SecretKeys {
		if strings.Contains(lowered, part) {
			return true
		}
	}
	return false
}

// isTruthy 等价 Python 的 `bool(x)`（空串/0/空容器/None 都是假值）。
func isTruthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		return item.String() != "" && item.String() != "0"
	case float64:
		return item != 0
	case int:
		return item != 0
	case []any:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	default:
		return true
	}
}

// decodeReplace 复刻 `bytes.decode("utf-8", errors="replace")`（**每个非法字节**一个 U+FFFD）。
func decodeReplace(raw []byte) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	out := strings.Builder{}
	for len(raw) > 0 {
		char, size := utf8.DecodeRune(raw)
		if char == utf8.RuneError && size == 1 {
			out.WriteRune(utf8.RuneError)
			raw = raw[1:]
			continue
		}
		out.Write(raw[:size])
		raw = raw[size:]
	}
	return out.String()
}

// decodeAny 把 JSON 文本解析回 `any`（拿不到 → 原样返回字符串）。
func decodeAny(text string) any {
	value, err := pyjson.Decode([]byte(text))
	if err != nil {
		return text
	}
	return value
}

// reflectToPyJSON 把 `[]map[string]any` 之类的容器折成 pyjson 能序列化的形状（保序对象也认）。
func reflectToPyJSON(value any) any {
	switch item := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, entry := range item {
			out[key] = reflectToPyJSON(entry)
		}
		return out
	case []map[string]any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, reflectToPyJSON(entry))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, reflectToPyJSON(entry))
		}
		return out
	}
	return value
}

// errorKind 给"调用本身失败"配一个类型名（金标把这一段掩成 `<ERR>`）。
func errorKind(err error) string {
	if err == nil {
		return "error"
	}
	if _, ok := err.(*os.PathError); ok {
		return "OSError"
	}
	return fmt.Sprintf("%T", err)
}
