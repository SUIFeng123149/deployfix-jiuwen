package selfcheck_test

import (
	"testing"

	"deployfix/src/internal/selfcheck"
)

func TestSkipLLMOmitsTheLLMCheck(t *testing.T) {
	deps := selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }})

	config := map[string]any{
		"llm": map[string]any{
			"providers": []any{map[string]any{
				"name": "api", "base_url": "https://api.example.com/v1",
				"api_key": "sk-...", "model": "deepseek-chat",
			}},
		},
	}

	run := func(skip bool) *selfcheck.Report {
		opts := selfcheck.DefaultOptions()
		opts.Config = config
		opts.SkipLLM = skip
		opts.ProjectRoot = t.TempDir()
		return selfcheck.RunSelfCheck(deps, opts)
	}

	withLLM := run(false)
	if !hasCheck(withLLM, "llm") {
		t.Fatal("不跳过时「LLM 就绪」必须在报告里（这是今天的行为）")
	}
	for _, check := range withLLM.Checks {
		if check.Key == "llm" && check.Status != selfcheck.BLOCK {
			t.Fatalf("干净配置（占位 key + 无本地兜底）该判 BLOCK，实际 %q", check.Status)
		}
	}

	skip := run(true)
	if hasCheck(skip, "llm") {
		t.Fatal("SkipLLM 为真时不许再跑「LLM 就绪」——否则确定性档在无 key 机器上根本进不去")
	}
}

// hasCheck 报告报告里有没有某个 key 的检查项。
func hasCheck(report *selfcheck.Report, key string) bool {
	for _, check := range report.Checks {
		if check.Key == key {
			return true
		}
	}
	return false
}
