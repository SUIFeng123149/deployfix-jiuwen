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

// 装配守卫之一：宿主探测面**必须显式注入** Which / FS（§10.4 第 43 条）。
//
// 零值 `HostDeps{}` 的后果是"看着像成功"的假结论：`Which` 为空 → `services.systemd` 与
// `cli_present` 恒 false（用户看到"这台机器没有 systemd / 没有 helm"），`FS` 为空 →
// distro 恒空。金标冻不住装配（金标里永远是注入的），所以这两条单独钉住。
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

// 装配守卫之三：工具链解析的注入点必填（`Resolver` 为 nil 时静默返回空表 = 把"待安装"
// 报成"不可用"，正是 §10.4 第 43 条那种最危险的缺口）。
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

// 工具链表的**顺序**是契约：缺项与提示都按这张表的顺序排（用户可见），而金标比对走
// `CanonicalString`（键排序）—— 顺序它一点都看不见。这里单独钉死，与
// `TestLoadBackendsKeepsFileOrder` 同一个理由（§10.4 第 49 条）。
//
// 期望顺序 = maven（注入）→ gradle（resolve）→ zeta / alpha（注入表里的其它 key，**按插入序**）。
// 若把注入表当成 Go map 迭代（或排序），这里会变成 alpha…zeta 而当场红。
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

// 注入表里没有的 key 才该问 `resolve`；**表里有但值为 null** 的 key 不能漏（`_toolchain_rows`
// 写的是 `if key in injected`，不是 `if injected.get(key)`）。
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
