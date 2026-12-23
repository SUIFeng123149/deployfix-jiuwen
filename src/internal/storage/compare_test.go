package storage_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// compareJSON 用**两侧共用的规范化文本**比对（键序无关、数字保字面量）。
func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText == wantText {
		return
	}
	t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
}

// maskConn 与 regen 的 `mask()` 同一套：临时根 → `<TMP>`、真实 home → `<HOME>`。
func maskConn(value any, root string) any {
	switch x := value.(type) {
	case string:
		out := strings.ReplaceAll(x, root, "<TMP>")
		if real, err := os.UserHomeDir(); err == nil && real != "" && real != "/" {
			out = strings.ReplaceAll(out, real, "<HOME>")
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskConn(item, root)
		}
		return out
	case map[string]string:
		out := map[string]any{}
		for key, item := range x {
			out[key] = maskConn(item, root)
		}
		return out
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, maskConn(item, root))
		}
		return out
	}
	return value
}

// objOf 把 `map[string]any` 折成保序对象（金标读取用）。
func objOf(table map[string]any) *pyjson.Object {
	keys := make([]string, 0, len(table))
	for key := range table {
		keys = append(keys, key)
	}
	fields := make([]pyjson.Field, 0, len(keys))
	for _, key := range keys {
		fields = append(fields, pyjson.F(key, table[key]))
	}
	return pyjson.NewObjectFrom(fields...)
}

func stringMapAny(table map[string]string) map[string]any {
	out := map[string]any{}
	for key, value := range table {
		out[key] = value
	}
	return out
}

func stringsToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func writeText(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatalf("建父目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("写 %s 失败：%v", path, err)
	}
}

var _ = regexp.MustCompile
