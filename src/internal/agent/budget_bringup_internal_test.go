package agent

import (
	"testing"

	"deployfix/src/internal/pyjson"
)

func TestDeployBudgetGateKeepsUsageWithoutWarnings(t *testing.T) {
	for _, mission := range []string{"bringup", "deploy"} {
		t.Run(mission, func(t *testing.T) {
			assertDeployBudgetGateSilent(t, mission)
		})
	}
}

func assertDeployBudgetGateSilent(t *testing.T, mission string) {
	t.Helper()
	var events []string
	a := &Agent{
		ctx:            &Context{Mission: mission},
		budgetLimit:    1000,
		budgetWarn:     60,
		budgetAsk:      85,
		closureReserve: 20,
		usage:          map[string]int{"prompt_tokens": 700, "completion_tokens": 0},
		deps: Deps{Emit: func(kind string, _ *pyjson.Object) {
			events = append(events, kind)
		}},
	}
	msgs := []any{}
	report := &Report{SessionID: "s-bringup"}

	if stop := a.budgetGate(report, &msgs, 1); stop != nil {
		t.Fatalf("部署会话不应被 token 预算结束：%+v", stop)
	}
	if len(events) != 0 {
		t.Fatalf("部署会话不应产生预算事件，实际 %v", events)
	}
	if len(msgs) != 0 {
		t.Fatalf("部署会话不应注入预算提醒，实际 %d 条", len(msgs))
	}
	if a.budgetWarned || a.budgetAsked || a.forcedClose {
		t.Fatalf("部署会话不应切换预算状态：warned=%v asked=%v forced=%v",
			a.budgetWarned, a.budgetAsked, a.forcedClose)
	}
	if got := a.usedTokens(); got != 700 {
		t.Fatalf("真实 token 用量必须继续保留，实际 %d", got)
	}
}
