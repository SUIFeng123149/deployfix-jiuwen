package capabilities_test

import (
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pyjson"
)

// noopFS 只用于"装配守卫"：不读任何文件、不认任何目录。
type noopFS struct{}

func (noopFS) ReadText(string) (string, error) { return "", nil }
func (noopFS) IsDir(string) bool               { return false }

func TestHostDepsRequireWhichAndFS(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("没接 Which/FS 时应当 panic（装配缺口不许静默降级成假结论）")
		}
		if !strings.Contains(fmt.Sprint(recovered), "Which/FS") {
			t.Fatalf("panic 文案应当点明缺的是 Which/FS：%v", recovered)
		}
	}()
	_ = capabilities.OSName(capabilities.HostDeps{}, nil)
}

// 装配守卫之二：`Platform` 六个函数一个都不能少（同上；这次是被调用的那一个缺）。
func TestHostDepsRequirePlatform(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("Platform 没接全时应当 panic")
		}
		if !strings.Contains(fmt.Sprint(recovered), "Platform") {
			t.Fatalf("panic 文案应当点明缺的是 Platform：%v", recovered)
		}
	}()
	_ = capabilities.SystemdAvailable(capabilities.HostDeps{
		Which: func(string) string { return "" },
		FS:    noopFS{},
	})
}

func TestToolchainRowsRequiresResolver(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("没接 Resolver 时应当 panic")
		}
		if !strings.Contains(fmt.Sprint(recovered), "Resolver") {
			t.Fatalf("panic 文案应当点明缺的是 Resolver：%v", recovered)
		}
	}()
	_ = capabilities.ToolchainRows(map[string]any{}, nil, nil)
}

func TestToolchainRowsKeepsInsertionOrder(t *testing.T) {
	injected := pyjson.NewObjectFrom(
		pyjson.F("zeta", pyjson.NewObjectFrom(
			pyjson.F("kind", "host"), pyjson.F("detail", "z"))),
		pyjson.F("maven", pyjson.NewObjectFrom(
			pyjson.F("kind", "host"), pyjson.F("detail", "m"))),
		pyjson.F("alpha", pyjson.NewObjectFrom(
			pyjson.F("kind", "none"), pyjson.F("detail", "a"))),
	)
	resolve := func(key string, root *string, config map[string]any) (any, error) {
		if key != "gradle" {
			t.Fatalf("只有 gradle 该走 resolve（注入表里已经有 maven/zeta/alpha），实际 %q", key)
		}
		return map[string]any{"kind": "container", "detail": "c"}, nil
	}
	rows := capabilities.ToolchainRows(map[string]any{}, injected, resolve)
	got := []string{}
	for _, field := range rows.Fields() {
		got = append(got, field.Key)
	}
	want := []string{"maven", "gradle", "zeta", "alpha"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("工具链行的顺序（用户可见）不对：got %v want %v", got, want)
	}
}

func TestToolchainRowsNullValueStillCountsAsInjected(t *testing.T) {
	called := []string{}
	resolve := func(key string, root *string, config map[string]any) (any, error) {
		called = append(called, key)
		return map[string]any{"kind": "host", "detail": "g"}, nil
	}
	injected := pyjson.NewObjectFrom(pyjson.F("maven", nil))
	rows := capabilities.ToolchainRows(map[string]any{}, injected, resolve)
	if strings.Join(called, ",") != "gradle" {
		t.Fatalf("只有 gradle 该走 resolve（maven 在表里、值为 null）：%v", called)
	}
	row := goldenRow(t, rows, "maven")
	if row != `{"detail":"","installable":false,"kind":"none"}` {
		t.Fatalf("null 走的是**对象**分支（`getattr(None, ...)`），期望 kind=none：%s", row)
	}
}

func goldenRow(t *testing.T, rows *pyjson.Object, key string) string {
	t.Helper()
	value, ok := rows.Get(key)
	if !ok {
		t.Fatalf("表里没有 %q：%v", key, rows.Fields())
	}
	return pyjson.CanonicalString(value)
}
