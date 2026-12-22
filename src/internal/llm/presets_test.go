package llm

// 用户第 3 条：供应商预设表的判据。
//
// 这张表是**界面下拉框的唯一来源**（界面不给第二份），所以"表本身对不对"必须自己钉住：
// 地址写错 = 用户选了预设也连不上，而那种错误在真机上只会表现为"拉不到模型"。

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

func TestPresetsTableIsCompleteAndSelfConsistent(t *testing.T) {
	rows := Presets()
	if len(rows) != 9 {
		t.Fatalf("预设表应当是 8 家 + 自定义 = 9 条，实际 %d 条", len(rows))
	}
	seen := map[string]bool{}
	for _, item := range rows {
		if item.ID == "" || item.Label == "" {
			t.Errorf("有条目缺 ID / Label：%+v", item)
		}
		if seen[item.ID] {
			t.Errorf("ID 重复：%s", item.ID)
		}
		seen[item.ID] = true
		if item.ModelsPath == "" {
			t.Errorf("%s 缺 ModelsPath", item.ID)
		}
		if item.ID == "custom" {
			if item.BaseURL != "" || item.Model != "" {
				t.Errorf("自定义那一档不该预填地址/模型：%+v", item)
			}
			continue
		}
		if item.Model == "" {
			t.Errorf("%s 缺默认模型（预设的意义就是「选中即可用」）", item.ID)
		}
		// 地址只许两种：真 https，或**本机回环**（只有 Ollama 那种本地服务）。
		switch {
		case strings.HasPrefix(item.BaseURL, "https://"):
		case strings.HasPrefix(item.BaseURL, "http://localhost"),
			strings.HasPrefix(item.BaseURL, "http://127.0.0.1"):
			if item.NeedsKey {
				t.Errorf("%s 是本机回环地址却要求密钥（本地服务不需要 key）：%+v", item.ID, item)
			}
		default:
			t.Errorf("%s 的接口地址既不是 https 也不是本机回环：%q", item.ID, item.BaseURL)
		}
		if item.NeedsKey && item.DocURL == "" {
			t.Errorf("%s 要密钥却没给 DocURL（用户不知道去哪申请）", item.ID)
		}
		if item.Note == "" {
			t.Errorf("%s 缺 Note（界面上那句人话）", item.ID)
		}
	}
	if !seen["ollama"] {
		t.Error("缺本机 Ollama 那一档（本地模型也是「真实供应商」里的一种）")
	}
	if !seen["deepseek"] {
		t.Error("缺 DeepSeek（本产品默认推荐的那家）")
	}
}

func TestPresetLookupByIDAndBaseURL(t *testing.T) {
	if item, ok := PresetByID("dashscope"); !ok || item.Label == "" {
		t.Errorf("按 ID 查不到 dashscope：%+v %v", item, ok)
	}
	if _, ok := PresetByID("no-such-provider"); ok {
		t.Error("不存在的 ID 不该查得到（否则界面会静默选中一条错的）")
	}
	// 反查按接口地址（用户从老配置打开设置页时靠它回填下拉）。
	if item, ok := PresetByBaseURL("https://api.deepseek.com/v1"); !ok || item.ID != "deepseek" {
		t.Errorf("按地址反查失败：%+v %v", item, ok)
	}
	if item, ok := PresetByBaseURL("https://api.deepseek.com/v1/"); !ok || item.ID != "deepseek" {
		t.Errorf("末尾多一个 `/` 也该认得出：%+v %v", item, ok)
	}
	if _, ok := PresetByBaseURL("https://example.com/v1"); ok {
		t.Error("不认识的地址不该反查得到")
	}
	if _, ok := PresetByBaseURL(""); ok {
		t.Error("空地址不该反查得到（否则「自定义」会被误判成某家预设）")
	}
}

func TestPresetsReturnsACopy(t *testing.T) {
	rows := Presets()
	rows[0].Label = "被改坏了"
	if again := Presets(); again[0].Label == "被改坏了" {
		t.Error("Presets() 必须给副本 —— 否则一个调用方就能污染全局那张表")
	}
}

// TestPresetsPayloadKeepsFieldOrder 钉住这一条响应**自己的**键序契约（界面按这些键取名）。
func TestPresetsPayloadKeepsFieldOrder(t *testing.T) {
	payload := PresetsPayload()
	if len(payload) != 9 {
		t.Fatalf("载荷条数不对：%d", len(payload))
	}
	obj, ok := payload[0].(*pyjson.Object)
	if !ok {
		t.Fatalf("载荷元素不是保序对象：%T", payload[0])
	}
	want := []string{"id", "label", "base_url", "model", "needs_key", "doc_url",
		"models_path", "note"}
	got := make([]string, 0, len(want))
	for _, field := range obj.Fields() {
		got = append(got, field.Key)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("预设载荷的键序变了：\n got %v\nwant %v", got, want)
	}
}

func TestOllamaTagsURLStripsTheV1Prefix(t *testing.T) {
	cases := map[string]string{
		"http://localhost:11434/v1":  "http://localhost:11434/api/tags",
		"http://localhost:11434/v1/": "http://localhost:11434/api/tags",
		"http://localhost:11434":     "http://localhost:11434/api/tags",
		"http://127.0.0.1:11434/v1":  "http://127.0.0.1:11434/api/tags",
	}
	for input, want := range cases {
		if got := OllamaTagsURL(input); got != want {
			t.Errorf("OllamaTagsURL(%q) = %q，期望 %q（`/v1/api/tags` 是 404）", input, got, want)
		}
	}
}
