package agent

import (
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// 状态转移的搭桥规则（v0.56.125，架构审查 R3）。
//
// 背景：主循环以前**每轮开头**都把状态压回 DIAGNOSE（`if State != APPROVE && != EXECUTE`），
// 图的是「下一步想去哪都合法」。代价是时间线上永远弹回 DIAGNOSE，而且每次压回本身
// 也算一次 `state_changed`（「其实什么都没发生」也被记成跳转）。
// 现在改成 `goState`：只在**真要转移**时搭桥（直连边不存在 ⇒ 先回 DIAGNOSE 再走）。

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

// 直连边不存在 ⇒ 经 DIAGNOSE 中转，且**两步都发事件**（中间态不许被抹掉）。
func TestGoStateBridgesThroughDiagnoseWhenTheEdgeIsMissing(t *testing.T) {
	// PLAN → VERIFY 在冻结的转移表里没有边（PLAN 只能去 APPROVE / ESCALATE / DIAGNOSE）。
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

// 直连边存在 ⇒ 一步到位（不许为了「统一」多走一跳）。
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

// 终局态连中转都走不通 ⇒ 返回 false 且**不动状态**（不许假装成功）。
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

// canEnterExecute 的判据必须和冻住的转移表逐格一致 —— 手写一张期望表，漂了就红。
func TestCanEnterExecuteMatchesTheFrozenTable(t *testing.T) {
	want := map[State]bool{
		StateIntake:      false, // INTAKE 只能去 FINGERPRINT
		StateFingerprint: true,  // FINGERPRINT → DIAGNOSE
		StateDiagnose:    true,  // 直连
		StatePlan:        true,  // PLAN → DIAGNOSE
		StateApprove:     true,  // 直连
		StateExecute:     true,  // 已经在了
		StateObserve:     true,  // OBSERVE → DIAGNOSE
		StateVerify:      true,  // VERIFY → DIAGNOSE
		StateSuccess:     false, // 终局
		StateHarvest:     false, // 终局
		StateEscalate:    true,  // ESCALATE → DIAGNOSE
	}
	for _, state := range States() {
		a, _ := newBridgeAgent(state)
		if got := a.canEnterExecute(); got != want[state] {
			t.Errorf("%v: canEnterExecute 期望 %v，实际 %v", state, want[state], got)
		}
	}
}

// 主循环**不许**再每轮把状态压回 DIAGNOSE —— 那条规则会把 PLAN / VERIFY 全抹平，
// 而且每次压回都发一条 state_changed（「没发生转移」被记成转移）。
func TestMainLoopDoesNotRepinTheStateEveryTurn(t *testing.T) {
	// 先剥掉整行注释：`agent.go` 的注释里**引用**了旧写法（那是给下一轮看的来龙去脉），
	// 不许因为"注释里出现过"就报红（v0.56.124 的 tier 守卫踩过同一个坑）。
	loop := stripLineComments(readSource(t, "agent.go"))
	if strings.Contains(loop, "a.flow.State != StateApprove && a.flow.State != StateExecute") {
		t.Fatal("主循环又把状态钉回 DIAGNOSE 了 —— 那会让 PLAN / VERIFY 活不过一轮（R3）")
	}
	// 相应地，写操作那条路必须走搭桥（否则 PLAN / VERIFY 真要写东西时转移会非法）。
	if !strings.Contains(readSource(t, "actions.go"), "a.goState(StateExecute, &iter)") {
		t.Fatal("写操作没有走 goState 搭桥")
	}
}

// stripLineComments 去掉整行注释（行内注释保留 —— 判据只关心**代码**里还有没有那行）。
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
