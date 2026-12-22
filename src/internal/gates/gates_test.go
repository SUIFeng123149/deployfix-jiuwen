package gates_test

import (
	"testing"

	"deployfix/src/internal/gates"
)

// 这一组是「替用户同意」的边界，边界外的一律不许补。
func TestDeployVerbsAreTheOnesThatGoActOnAProject(t *testing.T) {
	for _, verb := range []string{"up", "diagnose", "resume", "ask"} {
		if !gates.DeployVerbs(verb) {
			t.Fatalf("%q 是人敲下去要做事的命令，该补闸门", verb)
		}
	}
	for _, verb := range []string{"", "version", "eval", "service", "kb", "remote", "config", "gc"} {
		if gates.DeployVerbs(verb) {
			t.Fatalf("%q 不该顺手补闸门（eval 真开 Docker/占端口、service 写注册表、kb sync 大批出网）", verb)
		}
	}
}

func TestGateNamesAndExclusionsDoNotOverlap(t *testing.T) {
	names := gates.Names()
	if len(names) < 20 {
		t.Fatalf("只拿到 %d 道闸门 —— 清单被掏空了？", len(names))
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			t.Fatalf("%s 在清单里出现两次", name)
		}
		seen[name] = true
	}
	for name, why := range gates.Exclusions() {
		if seen[name] {
			t.Fatalf("%s 同时在「补」与「不补」两张表里", name)
		}
		if why == "" {
			t.Fatalf("排除项 %s 没写理由", name)
		}
	}
}
