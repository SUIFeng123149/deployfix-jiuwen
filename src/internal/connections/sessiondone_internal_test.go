package connections

import (
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/pyjson"
)

// stubChannel 一个「事件发完就不动」的通道：EOF 永远不会来（真 agent 只在 stdin 断开时退出）。
type stubChannel struct {
	events  []map[string]any
	release chan struct{}
	calls   []string
}

func (s *stubChannel) Call(method string, params *pyjson.Object) (map[string]any, error) {
	s.calls = append(s.calls, method)
	if method == "session.list" {
		return map[string]any{"sessions": []any{
			map[string]any{"id": "s1", "state": "DONE", "summary": "部署完成"},
		}}, nil
	}
	return map[string]any{}, nil
}

func (s *stubChannel) CapabilitiesMap() map[string]any            { return map[string]any{} }
func (s *stubChannel) SetOnApproval(func(map[string]any) bool)    {}
func (s *stubChannel) Close() int                                 { return 0 }
func (s *stubChannel) RespondApproval(map[string]any, bool) error { return nil }

// ReadEvent：先把脚本里的事件发完，然后**永远阻塞**（模拟 EOF 不来）。
func (s *stubChannel) ReadEvent() (map[string]any, bool, error) {
	if len(s.events) > 0 {
		event := s.events[0]
		s.events = s.events[1:]
		return event, true, nil
	}
	<-s.release
	return nil, false, nil
}

func pumpFor(t *testing.T, events []map[string]any) (string, *RemoteDeployResult, *stubChannel) {
	t.Helper()
	result := &RemoteDeployResult{SessionID: "s1"}
	channel := &stubChannel{events: events, release: make(chan struct{})}
	t.Cleanup(func() { close(channel.release) })
	type outcome struct{ value string }
	done := make(chan outcome, 1)
	go func() {
		done <- outcome{pump(channel, result, nil, DeployOptions{}, func(float64) {},
			func() float64 { return 0 }, func(string) {})}
	}()
	select {
	case got := <-done:
		return got.value, result, channel
	case <-time.After(2 * time.Second):
		t.Fatal("对端没有关闭通道，pump 就永远不返回了（`remote deploy` 会挂在这里）")
		return "", nil, nil
	}
}

// TestPumpStopsOnATerminalEvent —— 见到 `session_done` 就得收手：真 agent 常驻，EOF 不会来。
func TestPumpStopsOnATerminalEvent(t *testing.T) {
	outcome, result, _ := pumpFor(t, []map[string]any{
		{"type": "log", "seq": 1},
		{"type": "session_done", "seq": 2},
	})
	if outcome != outcomeSessionDone {
		t.Fatalf("结局 %q，期望 %q", outcome, outcomeSessionDone)
	}
	if len(result.Events) != 2 {
		t.Fatalf("事件条数 %d（终态事件本身也要记下来）", len(result.Events))
	}
}

// TestPumpStillFollowsNonTerminalEvents —— 别把「每来一条事件就收手」写成了。
func TestPumpStillFollowsNonTerminalEvents(t *testing.T) {
	result := &RemoteDeployResult{SessionID: "s1"}
	channel := &stubChannel{release: make(chan struct{})}
	done := make(chan string, 1)
	go func() {
		// 只有一条非终态事件，之后 ReadEvent 阻塞 —— pump 必须继续等。
		channel.events = append(channel.events, map[string]any{"type": "log", "seq": 1})
		done <- pump(channel, result, nil, DeployOptions{}, func(float64) {},
			func() float64 { return 0 }, func(string) {})
	}()
	select {
	case got := <-done:
		t.Fatalf("非终态事件之后 pump 就返回了（%q）—— 会丢后面的输出", got)
	case <-time.After(300 * time.Millisecond):
	}
	close(channel.release)
	if got := <-done; got != outcomeEOF {
		t.Fatalf("通道 EOF 之后结局 %q，期望 %q", got, outcomeEOF)
	}
}

// TestTerminalEventSetMatchesTheRemoteEngine —— 远端引擎发的是 `session_done`，
// 参考实现那组里偏偏没有它，这一条把「认得出」钉住。
func TestTerminalEventSetMatchesTheRemoteEngine(t *testing.T) {
	for _, name := range []string{"done", "job_done", "job_error", "session_cancelled", "session_done"} {
		if !isTerminalEvent(map[string]any{"type": name}) {
			t.Errorf("%q 应当算终态", name)
		}
	}
	for _, name := range []string{"log", "state", "approval_request", "", "DONE"} {
		if isTerminalEvent(map[string]any{"type": name}) {
			t.Errorf("%q 不该算终态（会提前收手、丢掉后续输出）", name)
		}
	}
}

// TestTerminalPayloadCarriesTheReason —— `session_done` 的 payload 里就写着「为什么停」，
// 而 `session.list` 那一行是 null：只问 list 会得到「ERROR，没有下文」。
func TestTerminalPayloadCarriesTheReason(t *testing.T) {
	event := map[string]any{"type": "session_done", "seq": 2, "payload": map[string]any{
		"state":   "ERROR",
		"summary": "Agent 会话未执行（闸门未开：DEPLOYFIX_LLM_ALLOW_NETWORK=1）",
	}}
	result := &RemoteDeployResult{SessionID: "s1"}
	rememberTerminal(result, event)
	if result.State != "ERROR" {
		t.Fatalf("state %q", result.State)
	}
	if !strings.Contains(result.Summary, "闸门未开") {
		t.Fatalf("summary 没带出原因：%q", result.Summary)
	}
	kept := &RemoteDeployResult{SessionID: "s1", State: "DONE", Summary: "已完成"}
	rememberTerminal(kept, event)
	if kept.State != "DONE" || kept.Summary != "已完成" {
		t.Fatalf("覆盖了已有结论：%q/%q", kept.State, kept.Summary)
	}
}
