package web

// `ask_user` 的 Web 端判据（v0.56.190）：**提问卡真的能挂出去、真的等到答案、真的回到模型手上**。
//
// 这三条测的是"通道"，不是措辞（措辞在 `internal/agent` 的那一份白盒里）。
// 它们必须存在的原因：`AskUser` 复用审批通道，而审批通道有一堆**只对审批成立**的语义
// （勾选 = 交付范围 / 拒绝 = 不放行 / 超时 = 拒绝）。提问卡借了同一条路，只要有一处没分开，
// 用户答一句"只能用 6300-6400"就会顺带在模型的上下文里长出一句"用户确认了本次部署范围"。

import (
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// TestAskUserCardCarriesTheQuestionAndTheOptions：卡片上要有问题原文与候选答案。
//
// 候选答案走 `plan_steps`（而不是新造一个键）：前端按 `kind == "question"` 把它渲染成
// 可点的候选按钮，**不会**渲染成计划步骤的 <pre>。新造键等于改审批卡的冻结形状（8 键）。
func TestAskUserCardCarriesTheQuestionAndTheOptions(t *testing.T) {
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	answer := make(chan struct {
		text     string
		answered bool
	}, 1)
	go func() {
		text, ok := session.AskUser("这个项目对外只能用 6300-6400 的端口，你想用哪个？",
			[]string{"6300", "6350", "6400"})
		answer <- struct {
			text     string
			answered bool
		}{text, ok}
	}()
	card := waitForApprovalCard(t, session)
	if kind, _ := card.Get("kind"); kind != "question" {
		t.Fatalf("卡片 kind 必须是 question，实得 %v", kind)
	}
	if description, _ := card.Get("description"); description != "这个项目对外只能用 6300-6400 的端口，你想用哪个？" {
		t.Errorf("卡片上要带问题原文，实得 %v", description)
	}
	steps, _ := card.Get("plan_steps")
	if pyjson.CanonicalString(pyjson.NewObjectFrom(pyjson.F("steps", steps))) != "{\"steps\":[\"6300\",\"6350\",\"6400\"]}" {
		t.Errorf("候选答案要进 plan_steps（顺序不变），实得 %v", steps)
	}
	if _, present := card.Get("scope_units"); present {
		t.Error("提问卡不许带 scope_units（那是计划卡的格子）")
	}
	// 卡片挂着的时候，提问闸门必须是关上的 —— 否则 agent 会一边等你答一边往下干。
	session.questionMu.Lock()
	open := session.questionOpen
	session.questionMu.Unlock()
	if !open {
		t.Error("卡片挂着时提问闸门必须关着（agent 应当停在这一句上）")
	}
	// 用户答了一句自由文本。
	reqID, _ := card.Get("req_id")
	session.SetApprovalSelection(reqID.(string), []string{"6350"})
	if !session.ResolveApproval(reqID.(string), true) {
		t.Fatal("ResolveApproval 应当认这条挂起中的提问")
	}
	select {
	case got := <-answer:
		if !got.answered || got.text != "6350" {
			t.Fatalf("答案要原样回到模型手上，实得 %q / answered=%v", got.text, got.answered)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("AskUser 没在 5 秒内返回")
	}
	// **关键分叉**：这答案只走 AskUser 那条路，不许再喂给"用户确认了交付范围"。
	if msgs := session.TakeUserMessages(); len(msgs) != 0 {
		t.Errorf("提问的答案不许当成\"用户确认了范围\"再喂一遍，实际 %#v", msgs)
	}
	if got := queueKinds(session); !containsKind(got, "approval_request") {
		t.Errorf("提问卡必须推 approval_request 事件（前端靠它出卡），实得 %v", got)
	}
}

// TestAskUserSkipIsNotAnAnswer：点「跳过」= 没答，不是"答了个空"。
func TestAskUserSkipIsNotAnAnswer(t *testing.T) {
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	done := make(chan bool, 1)
	go func() {
		text, answered := session.AskUser("要不要保留旧数据卷？", nil)
		if text != "" {
			t.Errorf("跳过时不许编一个答案，实得 %q", text)
		}
		done <- answered
	}()
	card := waitForApprovalCard(t, session)
	reqID, _ := card.Get("req_id")
	if !session.ResolveApproval(reqID.(string), false) {
		t.Fatal("ResolveApproval 应当认这条挂起中的提问")
	}
	select {
	case answered := <-done:
		if answered {
			t.Error("点了跳过却回了\"答了\"")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("AskUser 没在 5 秒内返回")
	}
	if msgs := session.TakeUserMessages(); len(msgs) != 0 {
		t.Errorf("跳过不该往待喂队列里塞东西，实际 %#v", msgs)
	}
}

// TestAskUserTimeoutIsNotAnAnswer：没人答（超时）也是"没答"，而且闸门要放开。
//
// 闸门不放开 = 会话从此卡死（`TakeUserMessages` 永远等下去），这比"没问到"严重得多，
// 所以这条同时钉 `questionOpen` 回到 false。
func TestAskUserTimeoutIsNotAnAnswer(t *testing.T) {
	session := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	done := make(chan bool, 1)
	go func() {
		_, answered := session.AskUser("用哪个端口？", []string{"6379"})
		done <- answered
	}()
	waitForApprovalCard(t, session)
	select {
	case answered := <-done:
		if answered {
			t.Error("超时（没人答）却回了\"答了\"")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("超时之后 AskUser 必须返回")
	}
	session.questionMu.Lock()
	open := session.questionOpen
	session.questionMu.Unlock()
	if open {
		t.Error("超时之后提问闸门必须放开，否则会话永久卡死")
	}
}

// TestAskUserHandlerIsNilUnderLocalPolicy：**没有前端就没有提问这条路**。
//
// CLI / 远程宿主走本地策略，那里没人能答卡片；`askUserHandler` 必须回 nil（让 `onAskUser`
// 如实告诉模型"问不到用户"），而不是推一张永远没人看的卡把会话挂死。
func TestAskUserHandlerIsNilUnderLocalPolicy(t *testing.T) {
	if askUserHandler(nil) != nil {
		t.Error("nil 会话不该有提问通道")
	}
	local := NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	// 装配不全会当场 panic（`LocalPolicy.Require`）—— 这里要的是"装上了"这个状态，
	// 两个回调的内容与判据无关（它们一次都不会被调用）。
	local.SetLocalPolicy(LocalPolicy{
		Approver: func(tools.ApprovalRequest) (bool, error) { return false, nil },
		Budget:   func(*pyjson.Object) (string, error) { return "continue", nil },
	})
	if askUserHandler(local) != nil {
		t.Error("走本地策略的会话没有提问通道（CLI 里没人能答那张卡）")
	}
	web := NewLiveSession("s2", "/proj", "bringup", pyjson.NewObject(), nil, fastTimeoutConfig())
	if askUserHandler(web) == nil {
		t.Error("Web 会话必须有提问通道（这是用户第 2 条的全部意义）")
	}
}

// containsKind 判事件序列里有没有某一类。
func containsKind(kinds []string, want string) bool {
	for _, kind := range kinds {
		if strings.TrimSpace(kind) == want {
			return true
		}
	}
	return false
}
