package web_test

// 第十九条轨道：**自检必须读真配置** —— 判据要走**真 TOML 解码器**，不许喂手写形状。
//
// 为什么单开一条（`docs/dev/go-lessons.md` 第 158⑤/169 条的第二次现形）：真机验收第一次跑
// `acceptance/68` ③.2 就红了 —— 我在单测里喂的是 `[]any{map[string]any{…}}`（金标那一侧
// 也是手写形状），而 `config.LoadConfig` 读真 `config.toml` 时 `[[llm.providers]]` 解出来是
// **`[]map[string]any`**。自检那一段按 `[]any` 取值 ⇒ **providers 恒空** ⇒ 用户存了 api_key
// 也永远看到「没有可用的 LLM provider（api_key 是占位符且无本地兜底）」
// —— 这正是用户 2026-09-23 报的原话（第四条的**第二个**成因）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/config"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/web"
)

func TestSelfcheckWorkReadsRealTOMLConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	key := strings.Repeat("k", 35)
	text := "[[llm.providers]]\n" +
		"name = \"api\"\n" +
		"base_url = \"https://api.deepseek.com/v1\"\n" +
		"model = \"deepseek-chat\"\n" +
		"api_key = \"" + key + "\"\n" +
		"priority = 1\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadConfig(path)
	if err != nil {
		t.Fatalf("真解码器读不出来：%v", err)
	}
	section, _ := loaded["llm"].(map[string]any)
	if section == nil {
		t.Fatalf("配置里没有 [llm] 段：%#v", loaded)
	}
	// 先把"真解码器给的是什么形状"钉下来（判据的输入面本身就是契约）。
	providers := section["providers"]
	if _, ok := providers.([]any); !ok {
		t.Logf("真解码器给的 providers 形状 = %T（自检那一层必须认得它）", providers)
	}

	closed := func(string) string { return "" }
	payload, err := web.SelfcheckWork(
		intake.System(intake.SystemOptions{GateEnv: closed}),
		selfcheck.System(selfcheck.SystemOptions{GateEnv: closed}),
		envfingerprint.System(envfingerprint.SystemOptions{GateEnv: closed}),
		loaded, "", false, nil)
	if err != nil {
		t.Fatalf("自检报错：%v", err)
	}
	row := selfcheckRow(t, payload, "llm")
	if row["status"] != "ok" {
		t.Fatalf("真配置里的密钥没被读到：status=%v detail=%v（providers 形状=%T）",
			row["status"], row["detail"], providers)
	}
	if detail, _ := row["detail"].(string); !strings.Contains(detail, "密钥可用") {
		t.Errorf("文案不对：%q", detail)
	}

	// 同一条真配置还要被**另外两个读者**看见（同一族缺陷的三个面）：
	//   · 能力表（`/api/v1/meta` 的 `llm.providers` 与"LLM 未配置"那条缺口）；
	//   · 网关（真调大模型时用的 provider 链）。
	caps := capabilities.ObjectAsMap(capabilities.Build(
		capabilities.System(capabilities.SystemOptions{
			Version: "9.9.9-test", Home: dir, GateEnv: closed,
		}),
		capabilities.BuildOptions{Config: loaded}))
	llmSection := asMap(caps["llm"])
	if llmSection == nil {
		t.Fatalf("能力表里没有 llm 段：%#v", caps["llm"])
	}
	if list := pyjson.AsList(llmSection["providers"]); len(list) != 1 {
		t.Errorf("能力表看到的 providers 条数不对：%d（真配置里有 1 条）", len(list))
	}
	missing := 0
	for _, raw := range pyjson.AsList(caps["missing"]) {
		if section := asMap(raw); section != nil && section["key"] == "llm" {
			missing++
		}
	}
	if missing != 0 {
		t.Errorf("能力表把「LLM 未配置」算成了缺口（真配置里有密钥）：%d 条", missing)
	}
	gateway, gatewayErr := llm.System(llm.SystemOptions{GateEnv: closed}).
		ForConfig(loaded, llm.ForConfigOptions{})
	if gatewayErr != nil {
		t.Fatalf("按真配置建网关失败：%v", gatewayErr)
	}
	if gateway == nil || len(gateway.Providers) == 0 {
		t.Fatalf("网关拿到的 provider 链是空的（真调大模型时会走不下去）：%+v", gateway)
	}
	if gateway.Providers[0].APIKey != key {
		t.Errorf("网关没读到密钥：%q", gateway.Providers[0].APIKey)
	}
}

// asMap 把"可能是 `*pyjson.Object`、也可能是 map"的那一格折成 map（读面判据用）。
func asMap(value any) map[string]any {
	switch item := value.(type) {
	case map[string]any:
		return item
	case *pyjson.Object:
		if item == nil {
			return nil
		}
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return nil
}
