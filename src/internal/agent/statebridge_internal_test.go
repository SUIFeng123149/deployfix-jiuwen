package agent

import (
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// bridgeStore 只记状态落库；其余方法空实现（StateFlow.Go 只用到 SetState）。
type bridgeStore struct{ states []string }

func (s *bridgeStore) Create(string, string, string, *pyjson.Object) {}
func (s *bridgeStore) SetState(_ string, state string, _ *int) {
	s.states = append(s.states, state)
}
func (s *bridgeStore) SetSummary(string, string)              {}
func (s *bridgeStore) SetTokens(string, *pyjson.Object)       {}
func (s *bridgeStore) SetProjectFacts(string, *pyjson.Object) {}
func (s *bridgeStore) Commands(string) []*pyjson.Object       { return nil }
func (s *bridgeStore) Patches(string) []*pyjson.Object        { return nil }

type bridgeEvent struct{ kind, from, state string }

func newBridgeAgent(initial State) (*Agent, *[]bridgeEvent) {
	events := &[]bridgeEvent{}
	emit := func(kind string, payload *pyjson.Object) {
		item := bridgeEvent{kind: kind}
		if payload != nil {
			item.from = objectStr(payload, "from")
			item.state = objectStr(payload, "state")
		}
		*events = append(*events, item)
	}
	store := &bridgeStore{}
	a := &Agent{
		ctx:  &Context{SessionID: "s-bridge"},
		flow: NewStateFlow(initial, store, emit),
	}
	return a, events
}

func TestGoStateBridgesThroughDiagnoseWhenTheEdgeIsMissing(t *testing.T) {
	a, events := newBridgeAgent(StatePlan)
	if !a.goState(StateVerify, nil) {
		t.Fatal("PLAN → VERIFY 应当能经 DIAGNOSE 中转")
	}
	if a.flow.State != StateVerify {
		t.Fatalf("中转之后应当是 VERIFY，实际 %v", a.flow.State)
	}
	if len(*events) != 2 {
		t.Fatalf("应当恰好两条 state_changed（PLAN→DIAGNOSE、DIAGNOSE→VERIFY），实际 %v", *events)
	}
	if (*events)[0].state != "DIAGNOSE" || (*events)[0].from != "PLAN" {
		t.Errorf("第一条应当是 PLAN→DIAGNOSE，实际 %+v", (*events)[0])
	}
	if (*events)[1].state != "VERIFY" || (*events)[1].from != "DIAGNOSE" {
		t.Errorf("第二条应当是 DIAGNOSE→VERIFY，实际 %+v", (*events)[1])
	}
	for _, item := range *events {
		if item.kind == "state_warning" {
			t.Fatalf("搭桥不该产生非法转移告警：%v", *events)
		}
	}
}

func TestGoStateTakesTheDirectEdgeWhenItExists(t *testing.T) {
	a, events := newBridgeAgent(StateDiagnose)
	if !a.goState(StatePlan, nil) {
		t.Fatal("DIAGNOSE → PLAN 是直连边，应当成功")
	}
	if a.flow.State != StatePlan {
		t.Fatalf("状态应当是 PLAN，实际 %v", a.flow.State)
	}
	if len(*events) != 1 || (*events)[0].from != "DIAGNOSE" || (*events)[0].state != "PLAN" {
		t.Fatalf("直连只该有一条 DIAGNOSE→PLAN，实际 %+v", *events)
	}
}

// 同态转移：不发事件（旧写法每轮压回 DIAGNOSE 的「自跳」就是从这里长出来的）。
func TestGoStateStaysQuietOnSameState(t *testing.T) {
	a, events := newBridgeAgent(StateDiagnose)
	if !a.goState(StateDiagnose, nil) {
		t.Fatal("同态应当直接返回 true")
	}
	if len(*events) != 0 {
		t.Fatalf("同态不该发任何事件，实际 %v", *events)
	}
}

func TestGoStateRefusesFromTerminalStates(t *testing.T) {
	for _, terminal := range []State{StateSuccess, StateHarvest} {
		a, events := newBridgeAgent(terminal)
		if a.goState(StateExecute, nil) {
			t.Fatalf("%v 不该能走到 EXECUTE", terminal)
		}
		if a.flow.State != terminal {
			t.Fatalf("%v 的状态不许被改动，实际 %v", terminal, a.flow.State)
		}
		if len(*events) != 0 {
			t.Fatalf("%v 不该发事件，实际 %v", terminal, *events)
		}
	}
}

func TestCanEnterExecuteMatchesTheFrozenTable(t *testing.T) {
	want := map[State]bool{
		StateIntake:      false, // INTAKE 只能去 FINGERPRINT
		StateFingerprint: true,
		StateDiagnose:    true, // 直连
		StatePlan:        true,
		StateApprove:     true, // 直连
		StateExecute:     true, // 已经在了
		StateObserve:     true,
		StateVerify:      true,
		StateSuccess:     false, // 终局
		StateHarvest:     false, // 终局
		StateEscalate:    true,
	}
	for _, state := range States() {
		a, _ := newBridgeAgent(state)
		if got := a.canEnterExecute(); got != want[state] {
			t.Errorf("%v: canEnterExecute 期望 %v，实际 %v", state, want[state], got)
		}
	}
}

func TestMainLoopDoesNotRepinTheStateEveryTurn(t *testing.T) {
	loop := stripLineComments(readSource(t, "agent.go"))
	if strings.Contains(loop, "a.flow.State != StateApprove && a.flow.State != StateExecute") {
		t.Fatal("主循环又把状态钉回 DIAGNOSE 了 —— 那会让 PLAN / VERIFY 活不过一轮（R3）")
	}
	// 相应地，写操作那条路必须走搭桥（否则 PLAN / VERIFY 真要写东西时转移会非法）。
	if !strings.Contains(readSource(t, "actions.go"), "a.goState(StateExecute, &iter)") {
		t.Fatal("写操作没有走 goState 搭桥")
	}
}

func stripLineComments(source string) string {
	kept := make([]string, 0, 64)
	for _, line := range strings.Split(source, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func readSource(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", name, err)
	}
	return string(raw)
}
