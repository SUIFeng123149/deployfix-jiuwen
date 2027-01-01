package compose_test

import (
	"testing"

	"deployfix/src/internal/compose"
)

func TestBackendNameCoversEveryCandidate(t *testing.T) {
	// 期望值按 CLI 名归并：standalone `docker-compose` 也是 docker 家族（它背后仍是
	// docker 守护进程与 docker CLI）。
	want := map[string]string{
		"docker":         "docker",
		"docker-compose": "docker",
		"podman":         "podman",
		"nerdctl":        "nerdctl",
	}
	seen := map[string]bool{}
	for _, candidate := range compose.Candidates() {
		if len(candidate.Cmd) == 0 {
			t.Fatalf("候选 %q 没有命令前缀", candidate.Label)
		}
		name := candidate.Cmd[0]
		expected, known := want[name]
		if !known {
			t.Fatalf("候选表里多了后端 %q，而 BackendName 的归一表没跟上 —— "+
				"漏掉它就会在这台机器上把「不是 docker」判成空串（P4 的降级因此失效）", name)
		}
		if got := compose.BackendName(candidate.Cmd); got != expected {
			t.Fatalf("命令行 %v 的后端名应为 %q，实得 %q", candidate.Cmd, expected, got)
		}
		seen[name] = true
	}
	for name := range want {
		if !seen[name] {
			t.Fatalf("候选表里没有 %q —— 这张归一表与候选表脱节了", name)
		}
	}
}

func TestBackendNameReturnsEmptyWhenUnknown(t *testing.T) {
	cases := []struct {
		name string
		cmd  []string
	}{
		{"空 argv", nil},
		{"空串元素", []string{""}},
		{"未知 CLI", []string{"crictl"}},
	}
	for _, c := range cases {
		if got := compose.BackendName(c.cmd); got != "" {
			t.Fatalf("%s：应当回空串（不猜），实得 %q", c.name, got)
		}
	}
}

func TestBackendNameReadsOnlyFirstElement(t *testing.T) {
	if got := compose.BackendName([]string{"podman", "compose", "-f", "x.yml"}); got != "podman" {
		t.Fatalf("应当是 podman，实得 %q", got)
	}
	if got := compose.BackendName([]string{"-f", "x.yml", "docker"}); got != "" {
		t.Fatalf("选项在第一位时不该被认成后端，实得 %q", got)
	}
}
