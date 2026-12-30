package settings_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/settings"
)

// 设置项目录（`settings.py`）的金标（P2 第二块）。
//
// 冻住的是**白名单 + 校验文案 + 归一化语义**：哪一项能被改、非法值回什么话（界面直接展示）、
// provider 的"空 key 保持原值"与 v0.50.0 那条"空列表拒绝覆盖"的安全网。
// 目录本体由 regen 导出成 `internal/settings/catalog.json`（`//go:embed`），这里比它的 sha256。
func TestGoldenSettings(t *testing.T) {
	cases, expected, err := golden.Load("settings")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	// Go 侧 overlay（Go-only 设置项）：登记在 `allowed_differences.json` 的 `all_defaults` 那条上
	// —— 有它 ⇒ 本域把这几组**剥离**后逐字节对平；没它 ⇒ 一律严格（等于"overlay 消失了"当场红）。
	allowed, err := golden.LoadAllowed("settings")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	overlay := overlayAllowed(allowed)
	root := t.TempDir()

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		raw, err := os.ReadFile(filepath.Join(golden.Root(), "internal", "settings", "catalog.json"))
		if err != nil {
			t.Fatalf("读 catalog.json 失败：%v", err)
		}
		sum := sha256.Sum256(append([]byte{}, raw...))
		if got, wantSum := hex.EncodeToString(sum[:]), golden.Str(want, "catalog_sha256"); got != wantSum {
			t.Fatalf("catalog sha256 不一致：got %s want %s", got, wantSum)
		}
		// 目录内容：组数 + 每组的项数（逐项文案由 sha256 兜住）。
		//
		// ⚠ overlay 那一组**不在**参考实现里（见 `allowed_differences.json` 的理由）⇒ 这里按
		// "参考 + Go-only" 校验，并且**参考那几组的 key 与项数一个都不许动**。
		wantCatalog := golden.Obj(golden.Value(want, "catalog"))
		wantGroups := golden.Arr(wantCatalog, "groups")
		goOnly := settings.GoOnlyGroupKeys()
		expectGroups := len(wantGroups)
		if overlay {
			expectGroups += len(goOnly)
		}
		if got := len(settings.CatalogGroups()); got != expectGroups {
			t.Fatalf("组数不一致：got %d want %d（overlay=%v，Go-only 组 %v）",
				got, expectGroups, overlay, goOnly)
		}
		for _, raw := range wantGroups {
			group := golden.Obj(raw)
			key := golden.Str(group, "key")
			wantItems := golden.Arr(group, "items")
			if got := len(settings.GroupItems(key)); got != len(wantItems) {
				t.Fatalf("%s 组项数不一致：got %d want %d", key, got, len(wantItems))
			}
		}
		if overlay {
			// overlay 组的项数也要有个下限判据（不然"注册了差异却什么都没加"会被放过）。
			for _, key := range goOnly {
				if len(settings.GroupItems(key)) == 0 {
					t.Errorf("Go-only 组 %s 一个项都没有（overlay 名义上注册了，实际是空的）", key)
				}
			}
		}
		compareJSON(t, "scopes", stringMapToAny(settings.Scopes()),
			golden.Value(wantCatalog, "scopes"))
	})

	t.Run("coerce", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "coerce"))
		for _, raw := range golden.Arr(cases, "coerce_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			got := callCoerce(c)
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("normalize_providers", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "normalize_providers"))
		for _, raw := range golden.Arr(cases, "provider_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			rows := asAny(golden.Value(c, "rows"))
			config := asMap(golden.Obj(golden.Value(c, "config")))
			normalized, err := settings.NormalizeProviders(rows, config)
			got := map[string]any{"ok": err == nil}
			if err != nil {
				got["message"] = err.Error()
			} else {
				got["rows"] = normalized
			}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("snapshot", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "snapshot"))
		for _, raw := range golden.Arr(cases, "snapshot_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			deps := caseDeps(t, c, root, nil)
			got := settings.Snapshot(deps)
			if overlay {
				// 剥离 Go-only 组（`allowed_differences.json` 的 `all_defaults` 那条登记了这件事），
				// 其余逐字节对平 —— 参考实现的每一组、每一项、每一个字段都还在判据里。
				got = stripGoOnlyGroups(got)
			}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})

	t.Run("apply", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "apply"))
		for _, raw := range golden.Arr(cases, "apply_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			written := []any{}
			deps := caseDeps(t, c, root, &written)
			result, err := settings.Apply(asAny(golden.Value(c, "items")), deps)
			got := map[string]any{"ok": err == nil, "written": written}
			if err != nil {
				got["message"] = err.Error()
			} else {
				got["result"] = result
			}
			compareJSON(t, id, maskConn(got, root), golden.Value(want, id))
		}
	})
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// overlayAllowed：本域是否登记了"Go 侧 overlay 多出来的设置组"这条允许差异。
//
// 判据是**清单里有没有登记**（而不是"代码里有没有 overlay"）：没登记 ⇒ 本域一律严格
// ⇒ overlay 一旦出现就当场红，逼着改的人回来登记（口径与其它域一致）。
func overlayAllowed(allowed golden.AllowedDifferences) bool {
	diff, ok := allowed["all_defaults"]
	if !ok {
		return false
	}
	// 理由里必须点名 overlay（空理由已经由 pytest 的
	// `test_allowed_differences_are_well_formed` 挡住；这里再要求"说的是同一件事"）。
	return strings.Contains(diff.Reason, "overlay")
}

// stripGoOnlyGroups 把 snapshot 里 Go-only 的组去掉（其余字段原样保留）。
func stripGoOnlyGroups(snapshot map[string]any) map[string]any {
	groups, ok := snapshot["groups"].([]any)
	if !ok {
		return snapshot
	}
	kept := make([]any, 0, len(groups))
	for _, raw := range groups {
		group, ok := raw.(map[string]any)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		if settings.IsGoOnlyGroup(strFieldForTest(group, "key")) {
			continue
		}
		kept = append(kept, raw)
	}
	out := make(map[string]any, len(snapshot))
	for key, value := range snapshot {
		out[key] = value
	}
	out["groups"] = kept
	return out
}

// strFieldForTest 取 map 里的字符串字段（测试内小工具：不用断言/不用 panic）。
func strFieldForTest(row map[string]any, key string) string {
	value, _ := row[key].(string)
	return value
}

func callCoerce(c *pyjson.Object) map[string]any {
	item, found := settings.Items[golden.Str(c, "path")]
	if !found {
		return map[string]any{"ok": false, "message": "未知设置项"}
	}
	value, err := settings.Coerce(item, asAny(golden.Value(c, "value")))
	if err != nil {
		return map[string]any{"ok": false, "message": err.Error()}
	}
	return map[string]any{"ok": true, "value": value}
}

// caseDeps 按用例造注入点：配置文件落在 `root/config.toml`（掩码后就是 `<TMP>/config.toml`）。
func caseDeps(t *testing.T, c *pyjson.Object, root string, written *[]any) settings.Deps {
	t.Helper()
	configPath := filepath.Join(root, "cfg-"+golden.Str(c, "id"), "config.toml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o777); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if text, ok := golden.Value(c, "user_toml").(string); ok && text != "" {
		if err := os.WriteFile(configPath, []byte(text), 0o600); err != nil {
			t.Fatalf("写用户配置失败：%v", err)
		}
	} else {
		_ = os.Remove(configPath)
	}
	config := asMap(golden.Obj(golden.Value(c, "config")))
	defaults := asMap(golden.Obj(golden.Value(c, "defaults")))
	deps := settings.Deps{
		LoadConfig: func() map[string]any { return config },
		Defaults:   defaults,
		ConfigPath: func() string { return configPath },
	}
	if written != nil {
		deps.WriteValues = func(scalars []settings.Scalar, providers []any) ([]string, error) {
			rows := []any{}
			changed := []string{}
			for _, scalar := range scalars {
				rows = append(rows, []any{scalar.Section, scalar.Key, scalar.Value})
				changed = append(changed, scalar.Section+"."+scalar.Key)
			}
			var providerValue any
			if providers != nil {
				providerValue = providers
				changed = append(changed, settings.ProvidersPath)
			}
			*written = append(*written, map[string]any{"path": "", "scalars": rows,
				"providers": providerValue})
			return changed, nil
		}
	}
	return deps
}

func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := goldenText(got)
	wantText := goldenText(want)
	if gotText == wantText {
		return
	}
	index := 0
	for index < len(wantText) && index < len(gotText) && wantText[index] == gotText[index] {
		index++
	}
	start := max(0, index-80)
	end := min(len(wantText), index+120)
	gotEnd := min(len(gotText), index+120)
	gotStart := min(start, gotEnd)
	t.Errorf("%s 与参考实现不一致（第 %d 字节）\n  参考: %q\n  Go  : %q",
		label, index, wantText[start:end], gotText[gotStart:gotEnd])
}

// goldenText 归一化旧金标里的跨平台临时路径占位符。
// 旧快照由 Linux 参考实现生成，Windows 上 Go 会返回反斜杠；这跟设置逻辑无关。
func goldenText(value any) string {
	text := pyjson.CanonicalString(value)
	text = strings.ReplaceAll(text, `<TMP>\\`, "<TMP>/")
	text = strings.ReplaceAll(text, "<TMP>\\\\", "<TMP>/")
	text = strings.ReplaceAll(text, `\config.toml`, "/config.toml")
	text = strings.ReplaceAll(text, `\/config.toml`, "/config.toml")
	return text
}

func maskConn(value any, root string) any {
	switch item := value.(type) {
	case string:
		out := strings.ReplaceAll(item, root, "<TMP>")
		if home, err := os.UserHomeDir(); err == nil && home != "" && home != "/" {
			out = strings.ReplaceAll(out, home, "<HOME>")
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, entry := range item {
			out[key] = maskConn(entry, root)
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, maskConn(entry, root))
		}
		return out
	}
	return value
}

func asAny(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		return asMap(item)
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, asAny(entry))
		}
		return out
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number)
		}
		if number, err := item.Float64(); err == nil {
			return number
		}
		return item.String()
	}
	return value
}

func asMap(obj *pyjson.Object) map[string]any {
	if obj == nil {
		return nil
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		out[field.Key] = asAny(field.Value)
	}
	return out
}

func stringMapToAny(table map[string]string) map[string]any {
	out := map[string]any{}
	for key, value := range table {
		out[key] = value
	}
	return out
}
