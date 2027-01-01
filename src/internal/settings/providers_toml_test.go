package settings

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/config"
	"deployfix/src/internal/pyjson"
)

const realConfigTOML = `[llm]
timeout_s = 240

[[llm.providers]]
name = "api"
base_url = "https://api.deepseek.com/v1"
model = "deepseek-chat"
api_key = "sk-abcdefghijklmn"
priority = 1

[[llm.providers]]
name = "ollama"
base_url = "http://localhost:11434/v1"
model = "qwen2.5:14b"
api_key = ""
`

func TestProvidersFromRealTOML(t *testing.T) {
	parsed, err := config.ParseTOML(realConfigTOML, "config.toml")
	if err != nil {
		t.Fatalf("真 TOML 文本解析失败：%v", err)
	}

	llm, ok := parsed["llm"].(map[string]any)
	if !ok {
		t.Fatalf("真 TOML 解出的 llm 不是 map[string]any：%T", parsed["llm"])
	}
	typed, ok := llm["providers"].([]map[string]any)
	if !ok {
		t.Fatalf("形状事实变了：真 TOML 的 llm.providers 是 %T，期望 []map[string]any"+
			"（`[[llm.providers]]` 是数组表；providerRows 认的形状要跟着变）", llm["providers"])
	}
	if len(typed) != 2 {
		t.Fatalf("真 TOML 解出 %d 个 provider，期望 2 个", len(typed))
	}
	defaultLLM, ok := config.Defaults()["llm"].(map[string]any)
	if !ok {
		t.Fatalf("默认模板的 llm 不是 map[string]any：%T", config.Defaults()["llm"])
	}
	if _, ok := defaultLLM["providers"].([]map[string]any); !ok {
		t.Fatalf("默认模板（新装用户的 config.toml）的 llm.providers 是 %T，期望 []map[string]any",
			defaultLLM["providers"])
	}

	rows := providersOf(parsed)
	if len(rows) != len(typed) {
		t.Fatalf("providersOf 从真 TOML 配置里解出 %d 行，配置里有 %d 个 provider"+
			"（0 行 = 当初那个缺陷：只认 []any）", len(rows), len(typed))
	}
	view := providerRows(parsed)
	if len(view) != 2 {
		t.Fatalf("providerRows 解出 %d 行，期望 2 行", len(view))
	}
	first, ok := view[0].(map[string]any)
	if !ok {
		t.Fatalf("providerRows 的第 1 行不是 map[string]any：%T", view[0])
	}
	if got := first["name"]; got != "api" {
		t.Errorf("第 1 行 name = %v，期望 api", got)
	}
	if got := first["api_key"]; got != "" {
		t.Errorf("第 1 行 api_key = %v，密钥**永不回显**（必须恒空）", got)
	}
	if got := first["has_key"]; got != true {
		t.Errorf("第 1 行 has_key = %v，期望 true（配置里有真 key）", got)
	}
	if got := first["key_hint"]; got != "sk-abc…klmn" {
		t.Errorf("第 1 行 key_hint = %v，期望掩码 sk-abc…klmn（首 6 + … + 末 4）", got)
	}
	if got := first["priority"]; got != 1 {
		t.Errorf("第 1 行 priority = %v，期望 1", got)
	}
	second, ok := view[1].(map[string]any)
	if !ok {
		t.Fatalf("providerRows 的第 2 行不是 map[string]any：%T", view[1])
	}
	if got := second["has_key"]; got != false {
		t.Errorf("第 2 行 has_key = %v，期望 false（api_key 为空）", got)
	}
	if got := second["key_hint"]; got != "" {
		t.Errorf("第 2 行 key_hint = %v，期望空（没有 key 就没有掩码）", got)
	}
	if got := second["priority"]; got != 2 {
		t.Errorf("第 2 行 priority = %v，期望 2（配置里没写 → 回落成下标 index+1）", got)
	}

	jsonShaped := map[string]any{"llm": map[string]any{"providers": []any{
		map[string]any{"name": "api", "base_url": "https://api.deepseek.com/v1",
			"model": "deepseek-chat", "api_key": "sk-abcdefghijklmn", "priority": 1},
		map[string]any{"name": "ollama", "base_url": "http://localhost:11434/v1",
			"model": "qwen2.5:14b", "api_key": ""},
	}}}
	if got, want := pyjson.CanonicalString(providerRows(jsonShaped)),
		pyjson.CanonicalString(providerRows(parsed)); got != want {
		t.Errorf("JSON 形状与 TOML 形状的解不一致\n  JSON: %s\n  TOML: %s", got, want)
	}
}

func TestSnapshotProvidersFromRealTOML(t *testing.T) {
	parsed, err := config.ParseTOML(realConfigTOML, "config.toml")
	if err != nil {
		t.Fatalf("真 TOML 文本解析失败：%v", err)
	}
	configPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(configPath, []byte(realConfigTOML), 0o600); err != nil {
		t.Fatalf("写临时 config.toml 失败：%v", err)
	}
	deps := Deps{
		LoadConfig: func() map[string]any { return parsed },
		Defaults:   config.Defaults(),
		ConfigPath: func() string { return configPath },
	}

	item := snapshotItem(t, Snapshot(deps), ProvidersPath)
	if got := item["source"]; got != "user" {
		t.Errorf("llm.providers 的 source = %v，期望 user（临时 config.toml 里写了它）", got)
	}
	rows, ok := item["value"].([]any)
	if !ok {
		t.Fatalf("llm.providers 的 value 不是 []any：%T", item["value"])
	}
	if len(rows) != 2 {
		t.Fatalf("llm.providers 的 value 有 %d 行，期望 2 行"+
			"（0 行 = 客户端设置页「当前值」整列塌空、表宽 80→71 的那个缺陷）", len(rows))
	}
	if _, ok := item["default"].([]map[string]any); !ok {
		t.Errorf("llm.providers 的 default 是 %T，期望 []map[string]any（默认模板的形状）",
			item["default"])
	}
}

func TestNormalizeProvidersKeepsKeyFromRealTOML(t *testing.T) {
	parsed, err := config.ParseTOML(realConfigTOML, "config.toml")
	if err != nil {
		t.Fatalf("真 TOML 文本解析失败：%v", err)
	}
	submitted := []any{map[string]any{"name": "api",
		"base_url": "https://api.deepseek.com/v1", "model": "deepseek-chat", "priority": 1}}
	normalized, err := NormalizeProviders(submitted, parsed)
	if err != nil {
		t.Fatalf("归一化失败：%v", err)
	}
	row, ok := normalized[0].(map[string]any)
	if !ok {
		t.Fatalf("归一化结果第 1 项不是 map[string]any：%T", normalized[0])
	}
	if got := row["api_key"]; got != "sk-abcdefghijklmn" {
		t.Errorf("空 api_key 没有从真 TOML 配置里回退：got %q want %q"+
			"（没回退 = 界面保存一次就把用户已配好的密钥抹掉）", got, "sk-abcdefghijklmn")
	}
}

// snapshotItem 从 Snapshot 的分组里按 path 找一项（找不到就 Fatal）。
func snapshotItem(t *testing.T, snapshot map[string]any, path string) map[string]any {
	t.Helper()
	groups, ok := snapshot["groups"].([]any)
	if !ok {
		t.Fatalf("snapshot 的 groups 不是 []any：%T", snapshot["groups"])
	}
	for _, rawGroup := range groups {
		group, ok := rawGroup.(map[string]any)
		if !ok {
			t.Fatalf("分组不是 map[string]any：%T", rawGroup)
		}
		items, ok := group["items"].([]any)
		if !ok {
			t.Fatalf("分组的 items 不是 []any：%T", group["items"])
		}
		for _, rawItem := range items {
			item, ok := rawItem.(map[string]any)
			if !ok {
				t.Fatalf("设置项不是 map[string]any：%T", rawItem)
			}
			if item["path"] == path {
				return item
			}
		}
	}
	t.Fatalf("snapshot 里找不到设置项 %s", path)
	return nil
}
