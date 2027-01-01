package sessionstate_test

import (
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/sessionstate"
)

func TestStatesStartWithTheAgentMachine(t *testing.T) {
	states := sessionstate.States()
	machine := agent.States()
	if len(states) < len(machine) {
		t.Fatalf("词表（%d）比状态机（%d）还短", len(states), len(machine))
	}
	for index, want := range machine {
		if states[index] != string(want) {
			t.Fatalf("第 %d 格：词表是 %q，状态机是 %q", index, states[index], want)
		}
	}
	// 状态机里的每一格都必须被判为合法值。
	for _, want := range machine {
		if !sessionstate.Valid(string(want)) {
			t.Errorf("状态机的 %v 不在词表里", want)
		}
	}
}

func TestWorkerOutcomesAreTerminal(t *testing.T) {
	for _, state := range []string{"CANCELLED", "BLOCKED", "ERROR"} {
		if !sessionstate.Valid(state) {
			t.Errorf("%s 应当在词表里", state)
		}
		if !sessionstate.Terminal(state) {
			t.Errorf("%s 必须是终态", state)
		}
	}
}

func TestTerminalSetIsExactlyTheSixOutcomes(t *testing.T) {
	want := map[string]bool{
		"SUCCESS": true, "HARVEST": true, "ESCALATE": true,
		"CANCELLED": true, "BLOCKED": true, "ERROR": true,
	}
	for _, state := range sessionstate.States() {
		if got := sessionstate.Terminal(state); got != want[state] {
			t.Errorf("%s: Terminal 期望 %v，实际 %v", state, want[state], got)
		}
	}
	// 未知值一律不是终态（宁可少回收，也不许把在跑的当终态）。
	for _, state := range []string{"", "DIAGNOSE2", "done", "harvest"} {
		if sessionstate.Terminal(state) {
			t.Errorf("%q 不是合法状态，不许判成终态", state)
		}
	}
}

// States 返回的是副本：调用方改它不许污染词表。
func TestStatesReturnsACopy(t *testing.T) {
	first := sessionstate.States()
	if len(first) == 0 {
		t.Fatal("词表为空")
	}
	original := first[0]
	first[0] = "TAMPERED"
	if got := sessionstate.States()[0]; got != original {
		t.Fatalf("States() 泄漏了内部切片：%q", got)
	}
}
