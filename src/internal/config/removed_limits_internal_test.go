package config

import "testing"

func TestDeepMergeDropsRemovedLimitsAtEveryLevel(t *testing.T) {
	got := DeepMerge(
		map[string]any{
			"agent": map[string]any{
				"max_iterations":      int64(30),
				"continuation_rounds": int64(30),
				"max_continuations":   int64(3),
				"log_tail_lines":      int64(30),
			},
			"approval": map[string]any{"timeout_s": int64(300), "tier0": "auto"},
		},
		map[string]any{
			"agent":    map[string]any{"max_iterations": int64(120)},
			"approval": map[string]any{"timeout_s": int64(0)},
		},
	)
	agent := got["agent"].(map[string]any)
	for _, key := range []string{"max_iterations", "continuation_rounds", "max_continuations"} {
		if _, present := agent[key]; present {
			t.Errorf("DeepMerge 不应保留旧轮次限制：%s", key)
		}
	}
	if agent["log_tail_lines"] != int64(30) {
		t.Error("DeepMerge 不应删除其他 Agent 设置")
	}
	approval := got["approval"].(map[string]any)
	if _, present := approval["timeout_s"]; present {
		t.Error("DeepMerge 不应保留旧审批超时")
	}
	if approval["tier0"] != "auto" {
		t.Error("DeepMerge 不应删除其他审批设置")
	}
}
