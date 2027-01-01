package sessionstate

// 声明序：agent 的 11 态（与 `agent.States()` 逐字对齐，守卫测试会比对）在前，
// worker 结局在后。顺序稳定，便于测试与大范围枚举。
var states = []string{
	"INTAKE", "FINGERPRINT", "DIAGNOSE", "PLAN", "APPROVE",
	"EXECUTE", "OBSERVE", "VERIFY", "SUCCESS", "HARVEST", "ESCALATE",
	// worker 结局（不是状态机的状态，是"这次会话怎么结束的"）
	"CANCELLED", "BLOCKED", "ERROR",
}

var terminal = map[string]bool{
	"SUCCESS": true, "HARVEST": true, "ESCALATE": true,
	"CANCELLED": true, "BLOCKED": true, "ERROR": true,
}

func States() []string {
	out := make([]string, len(states))
	copy(out, states)
	return out
}

func Valid(state string) bool {
	for _, item := range states {
		if item == state {
			return true
		}
	}
	return false
}

func Terminal(state string) bool { return terminal[state] }
