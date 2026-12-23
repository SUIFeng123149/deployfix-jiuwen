package connections

import "testing"

// TestOkAcceptsTheEnginesOwnSuccessStates —— Go 引擎把「成功」写成 `HARVEST`
// （`internal/agent/state.go` 的 `TERMINAL_STATES`，界面也按它判成功），
// 只认参考实现的 `DONE` 会让一次真成功的远端部署以退出码 1 收场。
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

// TestHarvestIsATerminalState —— 终态集合里没有 HARVEST 时，`session.list` 那一行
// 会被当成「还没结束」，收尾判定又退回靠事件 payload。
func TestHarvestIsATerminalState(t *testing.T) {
	if !TerminalStates["HARVEST"] {
		t.Fatal("HARVEST 必须算终态（Go 引擎的成功终态）")
	}
	if !TerminalStates["DONE"] {
		t.Fatal("DONE 仍要保留（参考实现与旧引擎）")
	}
}
