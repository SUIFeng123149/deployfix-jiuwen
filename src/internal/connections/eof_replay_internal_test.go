package connections

import (
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
)

// eofChannel 读完脚本事件后报 EOF，并记录有没有被问过 `session.list`。
type eofChannel struct {
	events    []map[string]any
	dead      bool // 是否已经 EOF
	askedList int
}

func (c *eofChannel) Call(method string, params *pyjson.Object) (map[string]any, error) {
	if method == "session.list" {
		c.askedList++
		return map[string]any{"sessions": []any{
			map[string]any{"id": "s1", "state": "DONE", "summary": "跑完了"},
		}}, nil
	}
	return map[string]any{}, nil
}
func (c *eofChannel) CapabilitiesMap() map[string]any         { return map[string]any{} }
func (c *eofChannel) SetOnApproval(func(map[string]any) bool) {}
func (c *eofChannel) Close() int                              { return 0 }
func (c *eofChannel) RespondApproval(map[string]any, bool) error {
	return nil
}
func (c *eofChannel) ReadEvent() (map[string]any, bool, error) {
	if len(c.events) > 0 {
		event := c.events[0]
		c.events = c.events[1:]
		return event, true, nil
	}
	c.dead = true
	return nil, false, nil
}

// AtEOF 通道死没死（D6 判据问的就是它）。
func (c *eofChannel) AtEOF() bool { return c.dead }

func TestDeploySkipsSessionListOnDeadChannel(t *testing.T) {
	channel := &eofChannel{events: []map[string]any{{"type": "log", "seq": 1}}}
	deps := System()
	zero := 0
	result := deps.Deploy(entryForTest(), "prod", DeployOptions{
		Location: "/srv/app", Mission: "bringup", MaxReconnects: &zero, MaxEvents: &zero,
	}, DeployWiring{
		OpenChannel: func(remote.Target) (DeployChannel, error) { return channel, nil },
		Now:         func() float64 { return 0 },
		Sleep:       func(float64) {},
	})
	if channel.askedList != 0 {
		t.Fatalf("通道已 EOF 却还问了 %d 次 session.list（D6：那是注定失败的往返）", channel.askedList)
	}
	if result.EndReason != "reconnect_failed" {
		t.Fatalf("结局 %q，期望 reconnect_failed（max_reconnects=0 时掉线即停）", result.EndReason)
	}
}

func TestDeployStillAsksSessionListOnLiveChannel(t *testing.T) {
	channel := &eofChannel{events: nil}
	channel.dead = false
	// 让 ReadEvent 报一次 EOF，但 AtEOF 恒 false（模拟不认识这个方法的对端/假件）。
	live := &liveEOFChannel{eofChannel: channel}
	deps := System()
	zero := 0
	deps.Deploy(entryForTest(), "prod", DeployOptions{
		Location: "/srv/app", Mission: "bringup", MaxReconnects: &zero, MaxEvents: &zero,
	}, DeployWiring{
		OpenChannel: func(remote.Target) (DeployChannel, error) { return live, nil },
		Now:         func() float64 { return 0 },
		Sleep:       func(float64) {},
	})
	if channel.askedList != 1 {
		t.Fatalf("通道没报 EOF 时应当照老路问一次 session.list，实际 %d 次", channel.askedList)
	}
}

// liveEOFChannel 不实现 AtEOF 的那一档（老对端 / 既有假件的形状）。
type liveEOFChannel struct{ *eofChannel }

func (c *liveEOFChannel) AtEOF() bool { return false }

func TestReplayablePrefersBufferedEvidence(t *testing.T) {
	cases := []struct {
		name    string
		payload map[string]any
		want    bool
	}{
		{"有 buffered + 提示性 note", map[string]any{"buffered": 3, "note": "补发了 3 条"}, true},
		{"有 buffered + 空 note", map[string]any{"buffered": 0}, true},
		{"只有 note（老对端：没有缓冲）", map[string]any{"note": "本进程没有缓冲"}, false},
		{"只有提示性 note（老对端：不许猜）", map[string]any{"note": "补发完成"}, false},
		{"两者都没有", map[string]any{}, true},
	}
	for _, testCase := range cases {
		if got := replayable(testCase.payload); got != testCase.want {
			t.Errorf("%s：replayable=%v，期望 %v", testCase.name, got, testCase.want)
		}
	}
}

// entryForTest 造一条最小可用的目标（Deploy 只读 Host/User/Port 与凭据）。
func entryForTest() remote.Target {
	return remote.Target{Host: "box", User: "tester", Port: 2222,
		Root: remote.DefaultRemoteRoot, Python: "python3"}
}
