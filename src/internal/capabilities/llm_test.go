package capabilities_test

import (
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pyjson"
)

// 装配守卫：LLM 探测面**必须显式注入 `ProbeOllama`**（§10.4 第 43 条）。
//
// 参考实现里 `_probe_ollama` 是真网络调用（httpx 探 `localhost:11434`）；零值注入点若静默
// 降级成"没有本地 Ollama"，用户看到的就是「LLM 未配置：providers 里既没有可用 api_key，
// 也没有本地兜底」这种**假话**（机器上明明在跑 Ollama）。金标冻不住装配（金标里它永远是
// 注入的），所以这条单独钉住。
func TestLLMRequiresProbeOllama(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("没接 ProbeOllama 时应当 panic（装配缺口不许静默降级）")
		}
		if !strings.Contains(fmt.Sprint(recovered), "ProbeOllama") {
			t.Fatalf("panic 文案应当点明缺的是 ProbeOllama：%v", recovered)
		}
	}()
	_ = capabilities.LLM(capabilities.LLMDeps{}, nil, nil)
}

// `llm` 对象的**键序**是契约（它原样进 `/api/v1/capabilities` 的 JSON），而金标比对走
// `CanonicalString`（键排序）看不出顺序 —— 与 `TestToolchainRowsKeepsInsertionOrder` 同一条
// 纪律（docs §10.4 第 49 条）。
func TestLLMKeepsFieldOrder(t *testing.T) {
	deps := capabilities.LLMDeps{ProbeOllama: func(string, float64) bool { return false }}
	config := map[string]any{"llm": map[string]any{"providers": []any{
		map[string]any{"name": "deepseek", "model": "deepseek-chat", "api_key": "sk-x"},
	}}}
	got := capabilities.LLM(deps, config, nil)
	compareFieldOrder(t, "llm", fieldKeys(got),
		[]string{"providers", "local_ollama", "key_env"})

	// provider 行自己的键序（name / model / configured）也是契约。
	providers, ok := got.Get("providers")
	if !ok {
		t.Fatal("llm 少了 providers")
	}
	items, _ := providers.([]any)
	if len(items) != 1 {
		t.Fatalf("providers 项数不对：%v", providers)
	}
	row, ok := items[0].(*pyjson.Object)
	if !ok || row == nil {
		t.Fatalf("provider 行不是保序对象：%T", items[0])
	}
	compareFieldOrder(t, "llm.providers[0]", fieldKeys(row),
		[]string{"name", "model", "configured"})
}

// 密钥值**绝不进能力表**：`configured` 只是布尔（这条是"密钥永不落盘"在探测面上的落实 ——
// 金标只比结构，这里显式断言整串文本里没有 key）。
func TestLLMNeverLeaksAPIKey(t *testing.T) {
	deps := capabilities.LLMDeps{ProbeOllama: func(string, float64) bool { return false }}
	got := capabilities.LLM(deps, map[string]any{
		"llm": map[string]any{"providers": []any{
			map[string]any{"name": "deepseek", "model": "m", "api_key": "sk-super-secret"},
		}},
	}, map[string]string{"DEPLOYFIX_API_KEY": "sk-from-env"})
	text := pyjson.CanonicalString(got)
	if strings.Contains(text, "sk-super-secret") || strings.Contains(text, "sk-from-env") {
		t.Fatalf("密钥泄漏进了能力表：%s", text)
	}
}

// fieldKeys 取保序对象的键序（对账"键序也是契约"那几条单测用）。
func fieldKeys(obj *pyjson.Object) []string {
	out := []string{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func compareFieldOrder(t *testing.T, label string, got []string, want []string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s 键序不对：got %v want %v", label, got, want)
	}
}
