package agent

import (
	"testing"

	"deployfix/src/internal/pyjson"
)

func readOnlyArgs(argv ...string) *pyjson.Object {
	items := make([]any, 0, len(argv))
	for _, item := range argv {
		items = append(items, item)
	}
	return pyjson.NewObjectFrom(pyjson.F("argv", items))
}

func TestSameReadOnlyCommandStopsCountingAsProgressAfterTwoRuns(t *testing.T) {
	var a Agent
	args := readOnlyArgs("git", "status")
	want := []bool{true, true, false, false}
	for i, expect := range want {
		if got := a.noteReadOnlyCommand(args); got != expect {
			t.Fatalf("第 %d 次同一条只读命令：算出 %v，期望 %v（前 %d 次算取证，之后算打转）",
				i+1, got, expect, exploreReadRepeat)
		}
	}
}

func TestDifferentReadOnlyCommandsEachCountAsProgress(t *testing.T) {
	var a Agent
	commands := [][]string{
		{"git", "status"},
		{"docker", "ps"},
		{"docker", "logs", "app"},
		{"git", "status"}, // 隔了几条再回头查同一件事：仍在"换着花样查"的额度内
	}
	for _, argv := range commands {
		if !a.noteReadOnlyCommand(readOnlyArgs(argv...)) {
			t.Fatalf("首次执行的 %v 必须算推进（换一条命令就是换了一个取证方向）", argv)
		}
	}
}

func TestReadOnlyCommandWithoutPayloadNeverCountsAsProgress(t *testing.T) {
	var a Agent
	if a.noteReadOnlyCommand(pyjson.NewObjectFrom()) {
		t.Fatal("取不到命令内容时不许算推进 —— 那会让护栏对任何空参数调用凭空失效")
	}
	if a.noteReadOnlyCommand(nil) {
		t.Fatal("nil 参数同样不许算推进")
	}
}
