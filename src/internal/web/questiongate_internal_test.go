package web

// v0.56.104（用户第 1 条）：**「向用户提问」的卡片必须真的挡住 agent**。
//
// 用户原话（2026-10-17）：「向用户提问的卡片（不是T1,T2,T3这种权限执行卡片）并没有进行
// 阻塞，导致后面的进程继续进行，即出现新的权限执行卡片」。
//
// 现场是 `scopewatch.go::fire` 发的那张「本次要部署哪些？」：它以前只在 watcher 自己的
// goroutine 上等用户（那里的注释原话就是「**不在 agent 的线程上**」）⇒ agent 主循环照跑，
// 这张卡还没人答，下一个工具（常常正是要审批的 T2/T3）已经弹出来了。
//
// 判据成对：
//
//	① 卡片挂着时 `TakeUserMessages`（agent 每轮必经）与 `Execute`（每次工具调用必经）都不许返回；
//	② 卡片有结局（`EndUserQuestion`）或会话被取消 ⇒ 立刻放行（取消不许咽成一次超时）。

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

// TestBeginUserQuestionDoesNotNest 闸门**不嵌套**：第二张卡 Begin 回 false，
// 且第一张卡的放行由第一张负责（免得两个 watcher 互相把对方的闸门关掉）。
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

// TestTakeUserMessagesWaitsForUserQuestion ① `TakeUserMessages` 必须停住。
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

// TestToolExecutionWaitsForUserQuestion ① `Execute` 也必须停住 —— 否则就是
// "卡片没人答、进程继续跑、又弹一张权限卡"的现场（用户第 1 条的后半句）。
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

// TestUserQuestionGateReleasesOnCancel ② 取消也放行：会话被用户取消时，
// 卡在这道闸门上的循环必须立刻醒过来，自己去走"会话已被用户取消"那条出口
// —— 不是憋到超时、也不是把取消咽掉。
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

// TestAwaitUserQuestionIsNoOpWithoutCard 没有卡挂着时是**空操作**（不能有隐含延迟）：
// 这条通道要接在 agent 每一轮、每一次工具调用上，多一次调度噪声都是净损失。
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
