package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

func scopeAttachUnit(label string, source string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("label", label),
		pyjson.F("kind", "frontend"),
		pyjson.F("source", source),
		pyjson.F("evidence", "README 里写着另一个仓库"))
}

func TestAttachScopeUnitsAddsRootAndRow(t *testing.T) {
	f := newAttachFixture(t)
	units := []*pyjson.Object{
		scopeAttachUnit("管理后台", "https://github.com/x/admin.git"),
		scopeAttachUnit("网关", "https://github.com/x/gateway.git"),
	}
	attached := f.workers.AttachScopeUnits(f.session.ID,
		[]string{"管理后台", "网关"}, units, f.root)
	if len(attached) != 2 {
		t.Fatalf("两个都勾了，应当都接进来：%d", len(attached))
	}
	roots := f.session.rootSetHandle()
	for _, item := range attached {
		root := pyStrOr(objectField(item, "root"))
		if !roots.Contains(root) {
			t.Errorf("接进来的根没进 cwd 白名单：%s", root)
		}
	}
	items := f.readAttachments(t)
	if len(items) != 2 {
		t.Errorf("组件清单应当有两格：%#v", items)
	}
	rows, err := registry.Deployed.Load(f.home)
	if err != nil {
		t.Fatalf("读登记表失败：%v", err)
	}
	seen := 0
	for _, row := range rows {
		if strings.Contains(pyStrOr(row.Str("source")), "github.com/x/") {
			seen++
		}
	}
	if seen != 2 {
		t.Errorf("两个组件应当各有一行登记：%d", seen)
	}
}

func TestAttachScopeUnitsSkipsUnselectedAndMissingSource(t *testing.T) {
	f := newAttachFixture(t)
	missing := pyjson.NewObjectFrom(
		pyjson.F("label", "本地缺失的那个"),
		pyjson.F("kind", "frontend"),
		pyjson.F("missing_path", "../web"))
	units := []*pyjson.Object{
		scopeAttachUnit("管理后台", "https://github.com/x/admin.git"),
		scopeAttachUnit("网关", "https://github.com/x/gateway.git"),
		missing,
	}
	attached := f.workers.AttachScopeUnits(f.session.ID, []string{"网关"}, units, f.root)
	if len(attached) != 1 {
		t.Fatalf("只勾了一个，应当只接一个：%d", len(attached))
	}
	if got := pyStrOr(objectField(attached[0], "location")); got != "https://github.com/x/gateway.git" {
		t.Errorf("接错了：%s", got)
	}
	// 没勾的那个不许进清单。
	items := f.readAttachments(t)
	if len(items) != 1 {
		t.Errorf("没勾的也进清单了：%#v", items)
	}
}

func TestAttachScopeUnitsIsIdempotent(t *testing.T) {
	f := newAttachFixture(t)
	units := []*pyjson.Object{scopeAttachUnit("管理后台", "https://github.com/x/admin.git")}
	if got := f.workers.AttachScopeUnits(f.session.ID, []string{"管理后台"}, units, f.root); len(got) != 1 {
		t.Fatalf("第一次应当接进来一个：%d", len(got))
	}
	if got := f.workers.AttachScopeUnits(f.session.ID, []string{"管理后台"}, units, f.root); len(got) != 0 {
		t.Errorf("重复勾选不该再接一次：%d", len(got))
	}
	if items := f.readAttachments(t); len(items) != 1 {
		t.Errorf("清单里应当还是一格：%#v", items)
	}
}

func TestAttachScopeUnitsRefusesWhenThereIsNoProjectRoot(t *testing.T) {
	f := newAttachFixture(t)
	bare := NewLiveSession("s9876543210", "", "bringup", pyjson.NewObjectFrom(),
		nil, map[string]any{})
	f.workers.items[bare.ID] = bare
	if got := f.workers.AttachScopeUnits(bare.ID,
		[]string{"管理后台"}, []*pyjson.Object{scopeAttachUnit("管理后台", "https://github.com/x/a.git")},
		""); len(got) != 0 {
		t.Errorf("没有项目根时不该接：%d", len(got))
	}
	if _, err := os.Stat(filepath.Join(f.workers.SessionDir(bare.ID), ComponentsFile)); err == nil {
		t.Errorf("什么都没接，清单文件不该出现")
	}
}

func TestScopeAttachMessageNamesEveryRoot(t *testing.T) {
	components := []*pyjson.Object{
		pyjson.NewObjectFrom(
			pyjson.F("location", "https://github.com/x/admin.git"),
			pyjson.F("root", "/w/admin")),
	}
	text := scopeAttachMessage(components)
	for _, want := range []string{"https://github.com/x/admin.git", "/w/admin", "cwd 越界"} {
		if !strings.Contains(text, want) {
			t.Errorf("消息里缺 %q：%s", want, text)
		}
	}
	if scopeAttachMessage(nil) != "" {
		t.Error("没接进来就不该多一条消息")
	}
}
