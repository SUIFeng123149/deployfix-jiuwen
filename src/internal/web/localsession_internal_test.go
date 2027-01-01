package web

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/events"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

func fastTimeoutConfig() map[string]any {
	return map[string]any{"approval": map[string]any{
		"timeout_s": 0.3, "heartbeat_s": 0.1,
	}}
}

func collectKinds(session *LiveSession) *[]string {
	kinds := &[]string{}
	session.Bus.Subscribe(func(event events.Event) { *kinds = append(*kinds, event.Type) })
	return kinds
}

func queueKinds(session *LiveSession) []string {
	out := []string{}
	for _, item := range session.Queue().Snapshot() {
		if value, present := item.Get("type"); present {
			if text, ok := value.(string); ok {
				out = append(out, text)
			}
		}
	}
	return out
}

func TestApprovalHandlerPrefersLocalPolicy(t *testing.T) {
	calls := 0
	seen := tools.ApprovalRequest{}
	session := NewLiveSession("s1", "/proj", "", pyjson.NewObject(), nil, fastTimeoutConfig())
	session.SetLocalPolicy(LocalPolicy{
		Approver: func(request tools.ApprovalRequest) (bool, error) {
			calls++
			seen = request
			return false, nil
		},
		Budget: func(*pyjson.Object) (string, error) { return "continue", nil },
	})
	busKinds := collectKinds(session)

	allowed := session.approvalHandler()(tools.ApprovalRequest{
		Kind: "command", Tier: 3, Danger: true, Command: "rm -rf /"})

	if allowed {
		t.Error("本地策略回了 false，出口必须回 false（不许被 Web 桥改写）")
	}
	if calls != 1 {
		t.Errorf("本地策略应当被调用 1 次，实际 %d", calls)
	}
	if seen.Command != "rm -rf /" || !seen.Danger || seen.Tier != 3 {
		t.Errorf("本地策略收到的请求被改写了：%+v", seen)
	}
	if slices.Contains(*busKinds, "approval_request") ||
		slices.Contains(queueKinds(session), "approval_request") {
		t.Errorf("装了本地策略之后**不许**再推 Web 审批卡片，实际队列：%v", queueKinds(session))
	}
	if session.PendingCount() != 0 {
		t.Errorf("装了本地策略之后未决清单必须恒空，实际 %d", session.PendingCount())
	}
}

func TestApprovalHandlerFallsBackToWebBridge(t *testing.T) {
	session := NewLiveSession("s1", "/proj", "", pyjson.NewObject(), nil, fastTimeoutConfig())
	busKinds := collectKinds(session)

	start := time.Now()
	allowed := session.approvalHandler()(tools.ApprovalRequest{
		Kind: "command", Tier: 2, Command: "systemctl restart nginx"})
	elapsed := time.Since(start)

	if allowed {
		t.Error("没人应答的审批必须按拒绝处理")
	}
	if !slices.Contains(queueKinds(session), "approval_request") &&
		!slices.Contains(*busKinds, "approval_request") {
		t.Errorf("Web 形态必须推审批卡片，实际队列：%v", queueKinds(session))
	}
	if elapsed > 3*time.Second {
		t.Errorf("这一格应当按配置的 timeout_s 到点就回，实际等了 %s", elapsed)
	}
}

func TestBudgetHandlersFollowTheSameSwitch(t *testing.T) {
	session := NewLiveSession("s1", "/proj", "", pyjson.NewObject(), nil, fastTimeoutConfig())
	if session.lateBudgetHandler() == nil {
		t.Error("Web 形态必须有 take_budget_choice（用户迟到的点选靠它生效）")
	}
	chosen := 0
	session.SetLocalPolicy(LocalPolicy{
		Approver: func(tools.ApprovalRequest) (bool, error) { return true, nil },
		Budget: func(*pyjson.Object) (string, error) {
			chosen++
			return "stop", nil
		},
	})
	busKinds := collectKinds(session)
	if got := session.budgetHandler()(pyjson.NewObjectFrom(pyjson.F("used_tokens", 1))); got != "stop" {
		t.Errorf("本地预算策略回 stop，出口必须回 stop，实际 %q", got)
	}
	if chosen != 1 {
		t.Errorf("本地预算策略应当被调用 1 次，实际 %d", chosen)
	}
	if session.lateBudgetHandler() != nil {
		t.Error("本地形态的迟到选择必须是 nil（参考实现 CLI 侧就没有这个钩子）")
	}
	if slices.Contains(*busKinds, "budget_request") ||
		slices.Contains(queueKinds(session), "budget_request") {
		t.Errorf("装了本地策略之后不许再推预算卡片，实际队列：%v", queueKinds(session))
	}
}

func TestRunSessionHandsThePolicyToTheAgent(t *testing.T) {
	source, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	for _, want := range []string{
		"approval := session.approvalHandler()",
		"budget := session.budgetHandler()",
		"lateBudget := session.lateBudgetHandler()",
		"ctx.RequestApproval = approval",
		"RequestApproval:  approval,",
		"RequestBudget:    budget,",
		"TakeBudgetChoice: lateBudget,",
	} {
		if !strings.Contains(string(source), want) {
			t.Errorf("run.go 里没有 %q —— 审批/预算的出口有一半没接上（那半边会悄悄回默认值）", want)
		}
	}
}
