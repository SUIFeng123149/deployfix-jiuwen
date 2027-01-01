package capabilities_test

import (
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pyjson"
)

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
