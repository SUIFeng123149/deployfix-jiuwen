package selfcheck_test

import (
	"testing"

	"deployfix/src/internal/selfcheck"
)

// M6 · N5：`Options.SkipLLM` 的判据（确定性执行档跳过「LLM 就绪」那一段）。
//
// 为什么需要它：确定性档的卖点是"没有 API key 的机器也能部署"，而自检第 9 段在没 key、
// 没本地 Ollama 时是 **BLOCK + manual**，`block_on_error` 默认 true ⇒ 用户进不了部署。
//
// 两条判据（互为反证）：
//
//	① 不跳过（零值 = 今天的行为）⇒ 「LLM 就绪」在报告里，且**阻断**（干净机器上必红）；
//	② 跳过 ⇒ **报告里一条 llm 都没有**，且报告不再被它阻断。
func TestSkipLLMOmitsTheLLMCheck(t *testing.T) {
	deps := selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }})

	// 干净配置：providers 里 api_key 是占位符、没有本地兜底 ⇒ 第 9 段必 BLOCK。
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

	// ① 默认（不跳过）：llm 那一段在，且是阻断。
	withLLM := run(false)
	if !hasCheck(withLLM, "llm") {
		t.Fatal("不跳过时「LLM 就绪」必须在报告里（这是今天的行为）")
	}
	for _, check := range withLLM.Checks {
		if check.Key == "llm" && check.Status != selfcheck.BLOCK {
			t.Fatalf("干净配置（占位 key + 无本地兜底）该判 BLOCK，实际 %q", check.Status)
		}
	}

	// ② 跳过：报告里一条 llm 都没有。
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
