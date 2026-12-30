package settings_test

// Go 侧 overlay 的**正面判据**（v0.56.66）。
//
// 为什么必须有这个文件：金标域里那两条"允许差异"是"**剥离** Go-only 组之后再逐字节对平"
// —— 剥离是**减法**，光有它挡不住"overlay 整个丢了"（那时金标全绿、设置页却少一项）。
// 所以这里从正面把 overlay 自己钉住：目录里有它、默认值是 `tray`、取值/来源对、
// **写盘路径真的是 `[client] close_action`**、非法值按标签报错、快照里也带上了它。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/settings"
)

// v0.56.184（用户第 3 条）：「完整对话保留期」是**可选周期**（3/7/14/30），默认 7。
//
// 用户原话：「会话不要完成后马上变成那种回放状态，设置一个可供自行选择的周期比如说3天，
// 7天之类的再变为那种压缩后的回放状态」。这一条钉住四件事：
// ① 目录里有它、默认值 7、四个选项齐；② 非法值按标签报错（界面直接展示那句话）；
// ③ 写盘路径是 `[history] detail_days`；④ `DetailDaysFor` 读得出来（返回非法/缺失都回默认）。
func TestHistoryDetailDaysIsConfigurable(t *testing.T) {
	item, found := settings.Items["history.detail_days"]
	if !found {
		t.Fatal("`history.detail_days` 不在白名单里（设置页 / `config set` 都会回「未知设置项」）")
	}
	if item.Kind != "choice" {
		t.Errorf("kind = %q，期望 choice（界面要画下拉框）", item.Kind)
	}
	if strings.Join(item.Choices, ",") != "3,7,14,30" {
		t.Errorf("choices = %v，期望 [3 7 14 30]", item.Choices)
	}
	if item.Label == "" || item.Hint == "" {
		t.Error("标签/提示不能空（设置页要显示它们）")
	}
	// 生效范围必须说得清"会话结束后按这个周期变成压缩回放"，而不是复用 session/engine 的旧文案。
	if text := settings.ScopeText(item.Scope); !strings.Contains(text, "压缩") {
		t.Errorf("生效范围文案 = %q（期望点明「结束后按这个周期变成压缩回放」）", text)
	}
	// 默认值：没配置过时快照里就是 "7"。
	deps := settings.Deps{
		LoadConfig: func() map[string]any { return map[string]any{} },
		Defaults:   map[string]any{},
		ConfigPath: func() string { return filepath.Join(t.TempDir(), "config.toml") },
	}
	payload := findGroupItem(t, settings.Snapshot(deps), "history", "history.detail_days")
	if payload["value"] != "7" || payload["default"] != "7" {
		t.Errorf("默认值 = value %v / default %v，期望都是 \"7\"", payload["value"], payload["default"])
	}
	if payload["source"] != "default" {
		t.Errorf("source = %v，期望 default", payload["source"])
	}
	// 非法值按标签报错（设置页会把这句话原样显示）。
	if _, err := settings.Coerce(item, "5"); err == nil {
		t.Error("认不出的周期必须报错（否则会写进一个界面不认的字）")
	} else if !strings.Contains(err.Error(), item.Label) {
		t.Errorf("报错要带上标签：%q", err.Error())
	}
	// 写盘路径：改它必须落成标量 `[history] detail_days`。
	var scalars []settings.Scalar
	deps.WriteValues = func(got []settings.Scalar, _ []any) ([]string, error) {
		scalars = got
		return []string{"history.detail_days"}, nil
	}
	if _, err := settings.Apply([]any{
		map[string]any{"path": "history.detail_days", "value": "3"},
	}, deps); err != nil {
		t.Fatalf("Apply 失败：%v", err)
	}
	if len(scalars) != 1 || scalars[0].Section != "history" || scalars[0].Key != "detail_days" ||
		scalars[0].Value != "3" {
		t.Fatalf("写盘标量不对：%+v", scalars)
	}
	// 读取侧：配置里有就用配置，没有/非法/<=0 一律回默认。
	cases := map[string]int{
		"":    settings.DefaultHistoryDetailDays,
		"3":   3,
		"30":  30,
		"abc": settings.DefaultHistoryDetailDays,
		"0":   settings.DefaultHistoryDetailDays,
	}
	for raw, want := range cases {
		cfg := map[string]any{}
		if raw != "" {
			cfg = map[string]any{"history": map[string]any{"detail_days": raw}}
		}
		if got := settings.DetailDaysFor(cfg); got != want {
			t.Errorf("DetailDaysFor(%q) = %d，期望 %d", raw, got, want)
		}
	}
	// 配置层是 TOML 解出来的 ⇒ 值可能是 int 而不是字符串。
	if got := settings.DetailDaysFor(map[string]any{
		"history": map[string]any{"detail_days": int64(14)},
	}); got != 14 {
		t.Errorf("DetailDaysFor(int 14) = %d，期望 14", got)
	}
}

func TestOverlayGroupIsInTheCatalog(t *testing.T) {
	keys := settings.GoOnlyGroupKeys()
	if len(keys) == 0 {
		t.Fatal("Go-only overlay 一个组都没有（`overlay.go` 的 `extraGroups()` 是空的？）")
	}
	groups := settings.CatalogGroups()
	found := map[string]bool{}
	for _, group := range groups {
		found[group.Key] = true
	}
	for _, key := range keys {
		if !found[key] {
			t.Errorf("Go-only 组 %s 不在目录里（overlay 没接上 `loadCatalog`）", key)
		}
		if len(settings.GroupItems(key)) == 0 {
			t.Errorf("Go-only 组 %s 一个项都没有", key)
		}
	}
	// overlay 必须排在**参考实现那几组之后**（不然会挪动它们的顺序，金标对不齐）。
	last := groups[len(groups)-1].Key
	if !settings.IsGoOnlyGroup(last) {
		t.Errorf("Go-only 组必须在目录末尾（最后一组是 %s）", last)
	}
}

func TestOverlayItemDefaultsToTray(t *testing.T) {
	item, found := settings.Items["client.close_action"]
	if !found {
		t.Fatal("`client.close_action` 不在白名单里（设置页 / `config set` 都会回「未知设置项」）")
	}
	if item.Kind != "choice" {
		t.Errorf("kind = %q，期望 choice（界面要画下拉框）", item.Kind)
	}
	if strings.Join(item.Choices, ",") != "tray,exit" {
		t.Errorf("choices = %v，期望 [tray exit]", item.Choices)
	}
	if item.Scope != "engine" {
		t.Errorf("scope = %q，期望 engine", item.Scope)
	}
	if item.Label == "" || item.Hint == "" {
		t.Error("标签/提示不能空（设置页要显示它们）")
	}
	// 取值：tray / exit 都收，别的一律按标签报错。
	if value, err := settings.Coerce(item, "exit"); err != nil || value != "exit" {
		t.Errorf("收 exit 失败：value=%v err=%v", value, err)
	}
	if _, err := settings.Coerce(item, "minimize"); err == nil {
		t.Error("认不出的值必须报错（否则会写进一个客户端不认的字）")
	} else if !strings.Contains(err.Error(), item.Label) {
		t.Errorf("报错要带上标签（界面直接展示这句话）：%q", err.Error())
	}
}

// 默认值来自 overlay（**不是** `config.DEFAULTS`）：读不到用户配置时，快照要回 `tray`。
func TestOverlaySnapshotShowsTheRealDefault(t *testing.T) {
	deps := settings.Deps{
		LoadConfig: func() map[string]any { return map[string]any{} },
		Defaults:   map[string]any{},
		ConfigPath: func() string { return filepath.Join(t.TempDir(), "config.toml") },
	}
	payload := findGroupItem(t, settings.Snapshot(deps), "client", "client.close_action")
	if payload["value"] != "tray" {
		t.Errorf("没配置过时 value = %v，期望 tray", payload["value"])
	}
	if payload["default"] != "tray" {
		t.Errorf("default = %v，期望 tray（overlay 自己那一格）", payload["default"])
	}
	if payload["source"] != "default" {
		t.Errorf("source = %v，期望 default", payload["source"])
	}
	if payload["scope_text"] != "需重启引擎/客户端" {
		t.Errorf("scope_text = %v（要与目录里的 scopes 对得上）", payload["scope_text"])
	}
}

// 用户真改过 ⇒ 来源变 `user`、值跟着变（这条是"设置页改完真的生效"的前半段）。
func TestOverlaySnapshotFollowsTheUserConfig(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.toml")
	if err := os.WriteFile(configPath, []byte("[client]\nclose_action = \"exit\"\n"), 0o600); err != nil {
		t.Fatalf("写用户配置失败：%v", err)
	}
	deps := settings.Deps{
		LoadConfig: func() map[string]any {
			return map[string]any{"client": map[string]any{"close_action": "exit"}}
		},
		Defaults:   map[string]any{},
		ConfigPath: func() string { return configPath },
	}
	payload := findGroupItem(t, settings.Snapshot(deps), "client", "client.close_action")
	if payload["value"] != "exit" {
		t.Errorf("value = %v，期望 exit", payload["value"])
	}
	if payload["source"] != "user" {
		t.Errorf("source = %v，期望 user", payload["source"])
	}
}

// **写盘路径**：改它必须落成标量 `[client] close_action`（界面的保存按钮走这一条）。
func TestOverlayApplyWritesTheClientSection(t *testing.T) {
	deps := settings.Deps{
		LoadConfig: func() map[string]any { return map[string]any{} },
		Defaults:   map[string]any{},
		ConfigPath: func() string { return filepath.Join(t.TempDir(), "config.toml") },
	}
	var scalars []settings.Scalar
	deps.WriteValues = func(got []settings.Scalar, _ []any) ([]string, error) {
		scalars = got
		changed := []string{}
		for _, scalar := range got {
			changed = append(changed, scalar.Section+"."+scalar.Key)
		}
		return changed, nil
	}
	result, err := settings.Apply([]any{
		map[string]any{"path": "client.close_action", "value": "exit"},
	}, deps)
	if err != nil {
		t.Fatalf("Apply 失败：%v", err)
	}
	if len(scalars) != 1 || scalars[0].Section != "client" || scalars[0].Key != "close_action" ||
		scalars[0].Value != "exit" {
		t.Fatalf("写盘标量不对：%+v", scalars)
	}
	changed, _ := result["changed"].([]any)
	if len(changed) != 1 || changed[0] != "client.close_action" {
		t.Errorf("changed = %v，期望 [client.close_action]", changed)
	}
	// 生效范围必须是"需重启引擎/客户端"那句话（设置页要显示它）。
	if scopes, ok := result["scopes"].(map[string][]string); ok {
		if _, found := scopes["需重启引擎/客户端"]; !found {
			t.Errorf("scopes 里没有「需重启引擎/客户端」：%v", scopes)
		}
	}
}

func TestJiuwenSettingsWriteNestedSections(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.toml")
	deps := settings.Deps{
		LoadConfig: func() map[string]any {
			return map[string]any{
				"jiuwen": map[string]any{
					"sandbox": map[string]any{"enabled": true},
					"memory": map[string]any{
						"enabled":       true,
						"embed_api_key": "sk-existing-secret",
					},
				},
			}
		},
		Defaults:   map[string]any{},
		ConfigPath: func() string { return configPath },
	}
	var scalars []settings.Scalar
	deps.WriteValues = func(got []settings.Scalar, _ []any) ([]string, error) {
		scalars = got
		changed := make([]string, 0, len(got))
		for _, scalar := range got {
			changed = append(changed, scalar.Section+"."+scalar.Key)
		}
		return changed, nil
	}
	result, err := settings.Apply([]any{
		map[string]any{"path": "jiuwen.sandbox.enabled", "value": false},
		map[string]any{"path": "jiuwen.sandbox.base_url", "value": "http://sandbox:8080"},
		map[string]any{"path": "jiuwen.memory.embed_base", "value": "https://api.example/v1/embeddings"},
		map[string]any{"path": "jiuwen.memory.embed_model", "value": "embed-demo"},
	}, deps)
	if err != nil {
		t.Fatalf("openJiuwen Apply failed: %v", err)
	}
	want := map[string]bool{
		"jiuwen.sandbox.enabled":    true,
		"jiuwen.sandbox.base_url":   true,
		"jiuwen.memory.embed_base":  true,
		"jiuwen.memory.embed_model": true,
	}
	for _, scalar := range scalars {
		path := scalar.Section + "." + scalar.Key
		if !want[path] {
			t.Errorf("unexpected scalar %s", path)
		}
		delete(want, path)
	}
	if len(want) != 0 {
		t.Errorf("missing scalars: %v", want)
	}
	scopes, _ := result["scopes"].(map[string][]string)
	if _, found := scopes["保存后重启妙手生效"]; !found {
		t.Errorf("restart scope missing: %v", scopes)
	}
	payload := findGroupItem(t, settings.Snapshot(deps), "jiuwen", "jiuwen.memory.embed_api_key")
	if payload["value"] != "" {
		t.Errorf("secret value must not be returned: %v", payload["value"])
	}
	if payload["has_value"] != true {
		t.Errorf("secret presence lost: %v", payload)
	}
}

func TestEmptySecretKeepsExistingValue(t *testing.T) {
	deps := settings.Deps{
		LoadConfig: func() map[string]any {
			return map[string]any{
				"jiuwen": map[string]any{
					"memory": map[string]any{"embed_api_key": "sk-existing-secret"},
				},
			}
		},
		Defaults:   map[string]any{},
		ConfigPath: func() string { return filepath.Join(t.TempDir(), "config.toml") },
	}
	var scalars []settings.Scalar
	deps.WriteValues = func(got []settings.Scalar, _ []any) ([]string, error) {
		scalars = got
		return nil, nil
	}
	result, err := settings.Apply([]any{
		map[string]any{"path": "jiuwen.memory.embed_api_key", "value": ""},
	}, deps)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if len(scalars) != 0 {
		t.Fatalf("empty secret must not overwrite the stored key: %+v", scalars)
	}
	changed, _ := result["changed"].([]any)
	if len(changed) != 0 {
		t.Fatalf("empty secret must not be reported as changed: %v", changed)
	}
}

// findGroupItem 在快照里找某一组某一项（找不到直接 Fatal —— 这条判据自身不许假绿）。
func findGroupItem(t *testing.T, snapshot map[string]any, groupKey, path string) map[string]any {
	t.Helper()
	groups, _ := snapshot["groups"].([]any)
	for _, raw := range groups {
		group, _ := raw.(map[string]any)
		if strFieldForTest(group, "key") != groupKey {
			continue
		}
		items, _ := group["items"].([]any)
		for _, itemRaw := range items {
			item, _ := itemRaw.(map[string]any)
			if strFieldForTest(item, "path") == path {
				return item
			}
		}
	}
	t.Fatalf("快照里找不到 %s/%s", groupKey, path)
	return nil
}
