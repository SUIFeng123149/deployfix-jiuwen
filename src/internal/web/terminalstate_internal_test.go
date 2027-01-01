package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

func terminalStateFixture(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		t.Fatalf("打开会话库失败：%v", err)
	}
	if err := db.Create("s-error", "/proj", "local", nil); err != nil {
		t.Fatalf("建会话行失败：%v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("关库失败：%v", err)
	}
	return home
}

func stateOf(t *testing.T, home, sessionID string) string {
	t.Helper()
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		t.Fatalf("重开会话库失败：%v", err)
	}
	defer func() { _ = db.Close() }()
	record, err := db.Get(sessionID)
	if err != nil {
		t.Fatalf("读会话行失败：%v", err)
	}
	if record == nil {
		t.Fatalf("会话行 %s 不见了", sessionID)
	}
	return recordText(record, "state")
}

func TestPersistTerminalStateWritesTheOutcome(t *testing.T) {
	home := terminalStateFixture(t)
	persistTerminalState(home, "s-error", pyjson.NewObjectFrom(pyjson.F("state", "ERROR")))
	if got := stateOf(t, home, "s-error"); got != "ERROR" {
		t.Fatalf("终局 ERROR 必须落进 sessions.state，实际 %q", got)
	}
}

func TestPersistTerminalStateCoversEveryTerminalOutcome(t *testing.T) {
	home := terminalStateFixture(t)
	for _, state := range []string{"SUCCESS", "HARVEST", "ESCALATE", "CANCELLED", "BLOCKED", "ERROR"} {
		persistTerminalState(home, "s-error", pyjson.NewObjectFrom(pyjson.F("state", state)))
		if got := stateOf(t, home, "s-error"); got != state {
			t.Errorf("%s 应当落库，实际 %q", state, got)
		}
	}
}

// 非终态一行都不许写：那个状态由 agent 自己负责，抢写会把「还在跑」改坏。
func TestPersistTerminalStateIgnoresNonTerminalAndUnknown(t *testing.T) {
	home := terminalStateFixture(t)
	for _, state := range []string{"DIAGNOSE", "EXECUTE", "PLAN", "WHATEVER", ""} {
		persistTerminalState(home, "s-error", pyjson.NewObjectFrom(pyjson.F("state", state)))
		if got := stateOf(t, home, "s-error"); got != store.InitialState {
			t.Errorf("%q 不是终态，不许写库（实际 %q）", state, got)
		}
	}
}

// 没有结果 / 没有 id / 没有 home 都不许崩（这条路径在生产里跑在会话收尾上）。
func TestPersistTerminalStateToleratesMissingInputs(t *testing.T) {
	home := terminalStateFixture(t)
	persistTerminalState(home, "s-error", nil)
	persistTerminalState(home, "", pyjson.NewObjectFrom(pyjson.F("state", "ERROR")))
	persistTerminalState("", "s-error", pyjson.NewObjectFrom(pyjson.F("state", "ERROR")))
	if got := stateOf(t, home, "s-error"); got != store.InitialState {
		t.Fatalf("缺输入时不许动库，实际 %q", got)
	}
}

// 行不存在时不许凭空造行（准备阶段就失败的会话没有 project_root 可写）：
// 那种会话交给 `gc.PruneOrphanDirs` 的年龄闸门，不在这里硬造一条假记录。
func TestPersistTerminalStateDoesNotCreateRows(t *testing.T) {
	home := t.TempDir()
	persistTerminalState(home, "s-missing", pyjson.NewObjectFrom(pyjson.F("state", "ERROR")))
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		t.Fatalf("打开会话库失败：%v", err)
	}
	defer func() { _ = db.Close() }()
	record, err := db.Get("s-missing")
	if err != nil {
		t.Fatalf("读会话行失败：%v", err)
	}
	if record != nil {
		t.Fatalf("不许凭空造行，却造出了 %v", record)
	}
}

func TestRunSessionPersistsTheTerminalState(t *testing.T) {
	source, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	code := stripGoComments(string(source))
	runAt := strings.Index(code, "runSessionSafely(local, session, sessionDir)")
	if runAt < 0 {
		t.Fatal("run.go 里找不到 `runSessionSafely(local, session, sessionDir)` 的调用")
	}
	persistAt := strings.Index(code[runAt:], "persistTerminalState(local.Home, session.ID, result)")
	if persistAt < 0 {
		t.Fatal("会话跑完之后没有把终局写进库（`persistTerminalState` 没被调用）—— 那 ERROR 就还是停在 DIAGNOSE")
	}
	if returnAt := strings.Index(code[runAt:], "return result"); returnAt >= 0 && returnAt < persistAt {
		t.Fatal("`persistTerminalState` 写在 `return result` 之后了（那一段永远不会执行）")
	}
}

// stripGoComments 剥掉整行与行尾注释（注释里引用被删掉的写法不算"还在写"）。
func stripGoComments(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		if at := strings.Index(line, "//"); at >= 0 {
			line = line[:at]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
