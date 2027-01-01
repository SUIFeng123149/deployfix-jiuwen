package connections

import "testing"

func TestOkAcceptsTheEnginesOwnSuccessStates(t *testing.T) {
	cases := []struct {
		state string
		err   string
		want  bool
	}{
		{"HARVEST", "", true},
		{"DONE", "", true},
		{"HARVEST", "收尾失败", false},
		{"ERROR", "", false},
		{"BLOCKED", "", false},
		{"ESCALATE", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		result := RemoteDeployResult{State: c.state, Error: c.err}
		if got := result.OK(); got != c.want {
			t.Fatalf("state=%q err=%q：得到 %v，期望 %v", c.state, c.err, got, c.want)
		}
	}
}

func TestHarvestIsATerminalState(t *testing.T) {
	if !TerminalStates["HARVEST"] {
		t.Fatal("HARVEST 必须算终态（Go 引擎的成功终态）")
	}
	if !TerminalStates["DONE"] {
		t.Fatal("DONE 仍要保留（参考实现与旧引擎）")
	}
}
