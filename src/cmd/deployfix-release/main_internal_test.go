package main

import (
	"path/filepath"
	"testing"

	"deployfix/src/internal/pyjson"
)

// 本入口自己的逻辑只有"折配置"这一处（其余都是转发给 `release.RunMain`），
// 所以守卫也钉在这一处：`*pyjson.Object` 的形状必须与 `internal/cli` 那份
// 同形适配（`internal/cli/pyvalue.go::objectOfMap`）——嵌套 map / 列表都要折下去，
// 否则 `[update].manifest_url` 这类**二级键**在 `release` 里读不到，
// 表现是"`--url` 覆盖配置"静默失效（`release/main.go:199-207`）。
func TestObjectOfMapFoldsNestedTables(t *testing.T) {
	object := objectOfMap(map[string]any{
		"update": map[string]any{
			"manifest_url": "https://example.invalid/versions.json",
			"enabled":      true,
		},
		"tags":  []any{"a", "b"},
		"count": 3,
	})
	// 一级：`update` 必须是对象而不是原始 map（`release` 对它调 `Get`）。
	update, present := object.Get("update")
	if !present {
		t.Fatalf("折出来的对象缺 update 键：%+v", object)
	}
	nested, ok := update.(*pyjson.Object)
	if !ok {
		t.Fatalf("update 折成了 %T，期望 *pyjson.Object", update)
	}
	if got, _ := nested.Get("manifest_url"); got != "https://example.invalid/versions.json" {
		t.Errorf("二级键没折下去：manifest_url = %v", got)
	}
	if got, _ := nested.Get("enabled"); got != true {
		t.Errorf("二级布尔值走样：enabled = %#v", got)
	}
	// 列表要逐项折、且**保持顺序**。
	list := pyjson.AsList(mustGetKey(t, object, "tags"))
	if len(list) != 2 || list[0] != "a" || list[1] != "b" {
		t.Errorf("列表折坏了：%+v", list)
	}
	if got, _ := object.Get("count"); got != 3 {
		t.Errorf("标量走样：count = %#v", got)
	}
}

// `loadConfigObject` 要能读真配置文件；文件不存在时必须与
// `config.LoadConfig` 同形（回默认值，**不报错**）。
func TestLoadConfigObjectOnMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "config.toml")
	object, err := loadConfigObject(missing)
	if err != nil {
		t.Fatalf("文件不存在不该报错（config.LoadConfig 会回默认值）：%v", err)
	}
	if object == nil || object.Len() == 0 {
		t.Fatalf("缺省配置折成了空对象：%+v", object)
	}
}

func mustGetKey(t *testing.T, object *pyjson.Object, key string) any {
	t.Helper()
	value, present := object.Get(key)
	if !present {
		t.Fatalf("对象里没有键 %s：%+v", key, object)
	}
	return value
}
