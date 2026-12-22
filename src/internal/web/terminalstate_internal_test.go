package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

// persistTerminalState 的判据（v0.56.126，架构审查 R4）。
//
// 为什么值得钉住：`sessions.state` 是 `internal/gc` 决定「这条会话能不能回收」的唯一依据。
// ERROR 这条结局以前**从来不写库** ⇒ 会话停在 DIAGNOSE：界面显示「诊断中」、目录永远不回收。
// 反过来的错误（把非终态写进去）会让 GC 把一个还在跑的会话删掉 —— 两侧都要有反证。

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

// 接线守卫：`RunSession` 的闭包**必须**在 `runSessionSafely` 返回之后调它。
//
// 为什么不满足于"函数写对了"：这条判据的价值全在"每次会话收尾都会跑"。漏了这一句，
// 单测照样全绿，而真机上 ERROR 依旧停在 DIAGNOSE —— 又是"存在性满足"那一类假账。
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
