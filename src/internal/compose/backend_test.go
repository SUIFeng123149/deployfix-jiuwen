package compose_test

import (
	"testing"

	"deployfix/src/internal/compose"
)

// P4（M0）：`BackendName` 是「本机 compose 后端是什么」的**唯一归一口径**。
//
// 判据分两半：
//
//	① 四个候选（`Candidates()`）逐个喂进去 ⇒ 名字必须与候选表一致；
//	   **这条是反证的关键** —— 候选表加了新后端却忘了改这里，当场红。
//	② 认不出来（空 argv / 未知 CLI）⇒ **空串**，不许猜成 docker —— 猜成 docker 会让
//	   非 docker 机器上那条"如实降级"悄悄失效，恰是 P4 要治的病。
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

// `-f` / `-p` 这类选项**不是**后端：只认 argv[0]。
func TestBackendNameReadsOnlyFirstElement(t *testing.T) {
	if got := compose.BackendName([]string{"podman", "compose", "-f", "x.yml"}); got != "podman" {
		t.Fatalf("应当是 podman，实得 %q", got)
	}
	if got := compose.BackendName([]string{"-f", "x.yml", "docker"}); got != "" {
		t.Fatalf("选项在第一位时不该被认成后端，实得 %q", got)
	}
}
