package web

import (
	"sync"
	"testing"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// gateSession 造一条最小的活会话（审批/预算都不需要参与这条判据）。
func gateSession() *LiveSession {
	return NewLiveSession("s1", "/proj", "bringup", pyjson.NewObject(), nil,
		map[string]any{"approval": map[string]any{"timeout_s": 0.3, "heartbeat_s": 0.1}})
}

// waitClosedWithin 等一个 channel 被关闭（等待上限由调用方给）。
func waitClosedWithin(t *testing.T, ch <-chan struct{}, limit time.Duration, what string) bool {
	t.Helper()
	select {
	case <-ch:
		return true
	case <-time.After(limit):
		t.Logf("%s：等了 %s 还没返回", what, limit)
		return false
	}
}

func TestBeginUserQuestionDoesNotNest(t *testing.T) {
	session := gateSession()
	if !session.BeginUserQuestion() {
		t.Fatal("第一次 Begin 必须成功")
	}
	if session.BeginUserQuestion() {
		t.Error("第二张卡不许嵌套（已经有一张挂着时 Begin 必须回 false）")
	}
	session.EndUserQuestion()
	if session.questionOpen {
		t.Error("End 之后闸门必须放开")
	}
	// 幂等：没有挂着的卡时 End 是空操作（不 panic）
	session.EndUserQuestion()
}

func TestTakeUserMessagesWaitsForUserQuestion(t *testing.T) {
	session := gateSession()
	if !session.BeginUserQuestion() {
		t.Fatal("Begin 失败")
	}
	done := make(chan []string, 1)
	go func() { done <- session.TakeUserMessages() }()

	select {
	case got := <-done:
		t.Fatalf("提问卡还挂着，取消息就不许返回（拿到 %#v）", got)
	case <-time.After(200 * time.Millisecond):
	}

	session.PushUserMessage("（系统）卡已经答了")
	session.EndUserQuestion()
	select {
	case got := <-done:
		if len(got) != 1 || got[0] != "（系统）卡已经答了" {
			t.Errorf("放行后应当拿到那条消息，实际 %#v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("End 之后 TakeUserMessages 必须立刻返回")
	}
}

// countingRegistry 是最小的 `agent.Registry` 假件：只数被真正执行了几次。
type countingRegistry struct {
	mu    sync.Mutex
	calls int
}

func (r *countingRegistry) Schemas() []any { return nil }

func (r *countingRegistry) Execute(name string, args *pyjson.Object,
	ctx *agent.Context) tools.ToolResult {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	return tools.ToolResult{OK: true, Output: "ran:" + name}
}

func (r *countingRegistry) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func TestToolExecutionWaitsForUserQuestion(t *testing.T) {
	session := gateSession()
	inner := &countingRegistry{}
	registry := portObserverRegistry{inner: inner, session: session}
	if !session.BeginUserQuestion() {
		t.Fatal("Begin 失败")
	}
	done := make(chan tools.ToolResult, 1)
	go func() {
		done <- registry.Execute("verify_probe", pyjson.NewObject(), &agent.Context{})
	}()
	select {
	case result := <-done:
		t.Fatalf("提问卡还挂着，工具就不许起（结果 %#v）", result)
	case <-time.After(200 * time.Millisecond):
	}
	if got := inner.count(); got != 0 {
		t.Fatalf("卡片挂着时一次工具都不许真跑，实际 %d 次", got)
	}

	session.EndUserQuestion()
	select {
	case result := <-done:
		if !result.OK || result.Output != "ran:verify_probe" {
			t.Errorf("放行后应当原样透传工具结果，实际 %#v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("End 之后 Execute 必须立刻返回")
	}
	if got := inner.count(); got != 1 {
		t.Errorf("放行后应当恰好真跑一次，实际 %d 次", got)
	}
}

func TestUserQuestionGateReleasesOnCancel(t *testing.T) {
	session := gateSession()
	if !session.BeginUserQuestion() {
		t.Fatal("Begin 失败")
	}
	done := make(chan struct{})
	go func() {
		session.AwaitUserQuestion()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("卡片挂着时 AwaitUserQuestion 不许返回")
	case <-time.After(150 * time.Millisecond):
	}
	if !session.Cancel() {
		t.Fatal("Cancel 应当成功")
	}
	if !waitClosedWithin(t, done, 2*time.Second, "取消后闸门放行") {
		t.Fatal("会话取消后 AwaitUserQuestion 必须立刻返回")
	}
}

func TestAwaitUserQuestionIsNoOpWithoutCard(t *testing.T) {
	session := gateSession()
	start := time.Now()
	session.AwaitUserQuestion()
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Errorf("没有卡片时 AwaitUserQuestion 必须立刻返回，实际花了 %s", elapsed)
	}
	// nil 会话也不许 panic（工具注册中心的包法在单测里可能没接会话）
	var nilSession *LiveSession
	nilSession.AwaitUserQuestion()
	nilSession.EndUserQuestion()
	if nilSession.BeginUserQuestion() {
		t.Error("nil 会话不许 Begin 成功")
	}
}
