package agent

import (
	"sort"
	"strings"

	"deployfix/src/internal/pyjson"
)

// State 是 Agent 的 11 个状态（`State(str, Enum)`）。
type State string

const (
	StateIntake      State = "INTAKE"
	StateFingerprint State = "FINGERPRINT"
	StateDiagnose    State = "DIAGNOSE"
	StatePlan        State = "PLAN"
	StateApprove     State = "APPROVE"
	StateExecute     State = "EXECUTE"
	StateObserve     State = "OBSERVE"
	StateVerify      State = "VERIFY"
	StateSuccess     State = "SUCCESS"
	StateHarvest     State = "HARVEST"
	StateEscalate    State = "ESCALATE"
)

// statesInOrder 是枚举声明序（`[s.value for s in State]`）。
var statesInOrder = []State{
	StateIntake, StateFingerprint, StateDiagnose, StatePlan, StateApprove,
	StateExecute, StateObserve, StateVerify, StateSuccess, StateHarvest, StateEscalate,
}

// States 返回 11 个状态的声明序（`constants` 与装配守卫用）。
func States() []State {
	out := make([]State, len(statesInOrder))
	copy(out, statesInOrder)
	return out
}

var AllowedTransitions = map[State][]State{
	StateIntake:      {StateFingerprint},
	StateFingerprint: {StateDiagnose},
	StateDiagnose:    {StatePlan, StateExecute, StateVerify, StateEscalate},
	StatePlan:        {StateApprove, StateEscalate, StateDiagnose},
	StateApprove:     {StateExecute, StateDiagnose, StateEscalate, StateVerify, StatePlan},
	StateExecute:     {StateObserve, StateVerify, StateDiagnose, StatePlan, StateEscalate},
	StateObserve:     {StateDiagnose, StateVerify, StateEscalate},
	StateVerify:      {StateSuccess, StateDiagnose, StateEscalate},
	StateSuccess:     {StateHarvest},
	StateHarvest:     {},
	StateEscalate:    {StateDiagnose},
}

// TerminalStates 是终止态（`TERMINAL_STATES = frozenset({State.HARVEST})`）。
var TerminalStates = []State{StateHarvest}

type TransitionError struct {
	Src State
	Dst State
}

func (e TransitionError) Error() string {
	return "非法状态转移: " + string(e.Src) + " → " + string(e.Dst)
}

func CanTransition(src State, dst State) bool {
	for _, item := range AllowedTransitions[src] {
		if item == dst {
			return true
		}
	}
	return false
}

func AssertTransition(src State, dst State) error {
	if !CanTransition(src, dst) {
		return TransitionError{Src: src, Dst: dst}
	}
	return nil
}

func StateRow(src State) *pyjson.Object {
	out := pyjson.NewObjectFrom()
	for _, dst := range statesInOrder {
		out.Set(string(dst), CanTransition(src, dst))
	}
	return out
}

func SortedTargets(src State) []any {
	items := make([]string, 0, len(AllowedTransitions[src]))
	for _, dst := range AllowedTransitions[src] {
		items = append(items, string(dst))
	}
	sort.Strings(items)
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

type StateFlow struct {
	State State
	Store Store
	Emit  EmitFunc
}

// NewStateFlow 建一个从 `initial` 起步的流程封装。
func NewStateFlow(initial State, store Store, emit EmitFunc) *StateFlow {
	return &StateFlow{State: initial, Store: store, Emit: emit}
}

func (f *StateFlow) Go(target State, sessionID string, iteration *int) {
	if target == f.State {
		return
	}
	if err := AssertTransition(f.State, target); err != nil {
		f.Emit("state_warning", pyjson.NewObjectFrom(pyjson.F("message", err.Error())))
		return
	}
	from := f.State
	f.State = target
	if f.Store != nil {
		f.Store.SetState(sessionID, string(target), iteration)
	}
	f.Emit("state_changed", pyjson.NewObjectFrom(
		pyjson.F("state", string(target)),
		pyjson.F("from", string(from)),
	))
}

func stateList(items []State) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, string(item))
	}
	return out
}

// joinStates 是给人看的紧凑形式（诊断/文档）。
func joinStates(items []State) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, string(item))
	}
	return strings.Join(parts, "、")
}
