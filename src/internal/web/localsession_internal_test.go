package web

// 本地会话装配的**白盒**判据（第十二批 · T 轨）：
// "审批 / 预算到底走哪条路"这件事在 `runSessionInner` 里只有一行（三个 handler），
// 而它是**安全面**的落点（D10：审批永不静默放行；装了本地策略就不该再等前端）。
// 黑盒测不到"Web 审批桥一次都没被调用"，所以这几条放在包内。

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

// fastTimeoutConfig 让 Web 审批桥在一次调用里**必定超时**（默认 300s 的单测跑不动）。
func fastTimeoutConfig() map[string]any {
	return map[string]any{"approval": map[string]any{
		"timeout_s": 0.3, "heartbeat_s": 0.1,
	}}
}

// collectKinds 把会话**事件队列**里的事件类型按顺序收下来。
//
// ⚠ 读的是 `Queue()` 而**不是** `Bus`：审批桥与预算桥的事件是 `_push` 直推队列的
// （`live.go::Push`），总线只承载 Agent / 工具那一路（`SubscribeBus` 把它们转进队列）。
// 两条路都要看，所以这个助手故意取"最终那条队列"——它就是 SSE / 前端看到的那一份。
func collectKinds(session *LiveSession) *[]string {
	kinds := &[]string{}
	session.Bus.Subscribe(func(event events.Event) { *kinds = append(*kinds, event.Type) })
	return kinds
}

// queueKinds 取事件队列快照里的类型序列（SSE 那一份的口径）。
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

// TestApprovalHandlerPrefersLocalPolicy：装了本地策略之后，
// **审批只走本地策略** —— Web 审批桥那张卡片一次都不推、未决清单恒空（不等前端）。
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

// TestApprovalHandlerFallsBackToWebBridge：**没装**本地策略 = Web 形态，
// 行为一个字不变（推卡片 → 超时 → 按拒绝）。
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

// TestBudgetHandlersFollowTheSameSwitch：预算那一半与审批同一条开关；
// 本地形态**没有**"迟到选择"（参考实现里 CLI 的 ToolContext 就没有 take_budget_choice）。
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

// TestRunSessionHandsThePolicyToTheAgent：**Runner 那一层**真的把那三个 handler 交给了
// 工具上下文与 Agent 上下文（这是"命令审批走本地策略"能成立的最后一环）。
//
// ⚠ **判据强度上限（如实登记，与 `backfill_wiring_test.go` 同一条口径）**：这是**字符串**
// 判据 —— 把赋值写成死代码时照样绿。它拦的是"谁把这三行接线删了/漏了一处"；
// "本地策略真的被调用到了"由上面三条运行时判据（`approvalHandler` / `budgetHandler`）
// 与真机验收 `acceptance/62` ②.2 的**真跑一次会话**判红。
func TestRunSessionHandsThePolicyToTheAgent(t *testing.T) {
	// 这一条是**结构性**的：`run.go` 里 `approval` / `budget` / `lateBudget` 三个局部变量
	// 必须同时喂给 `tools.ToolContext` 与 `agent.Context`（漏一处 = 那一半悄悄回默认值）。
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
