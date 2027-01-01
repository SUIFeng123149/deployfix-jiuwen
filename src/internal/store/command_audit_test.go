package store_test

import (
	"path/filepath"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

func TestStartCommandLandsARowThatReadsAsStillRunning(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}
	id, err := st.StartCommand("s1", []any{"/bin/sh", "-c", "sleep 30"}, 1, "auto")
	if err != nil {
		t.Fatalf("预落一行失败：%v", err)
	}
	if id <= 0 {
		t.Fatalf("回填要用行 id 定位，拿到 %d", id)
	}
	cmds, err := st.Commands("s1")
	if err != nil || len(cmds) != 1 {
		t.Fatalf("预落之后库里就该看得见：%v %v", cmds, err)
	}
	if code, _ := cmds[0].Get("exit_code"); code != nil {
		t.Fatalf("还在跑的命令 exit_code 必须是 NULL，拿到 %v", code)
	}
	argv, _ := cmds[0].Get("argv")
	if argv != `["/bin/sh", "-c", "sleep 30"]` {
		t.Fatalf("argv 文本不是 Python 风格：%v", argv)
	}
}

func TestFinishCommandBackfillsTheExitCode(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}
	id, err := st.StartCommand("s1", []any{"echo", "hi"}, 1, "auto")
	if err != nil {
		t.Fatal(err)
	}
	code := 3
	if err := st.FinishCommand(id, &code, ""); err != nil {
		t.Fatalf("回填退出码失败：%v", err)
	}
	cmds, _ := st.Commands("s1")
	if len(cmds) != 1 {
		t.Fatalf("回填不该多出一行：%v", cmds)
	}
	got, _ := cmds[0].Get("exit_code")
	if got != int64(3) {
		t.Fatalf("退出码应当回填 3，拿到 %v", got)
	}
}

func TestFinishCommandNilKeepsTheRowOpen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}
	id, err := st.StartCommand("s1", []any{"echo", "hi"}, 1, "auto")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishCommand(id, nil, ""); err != nil {
		t.Fatalf("nil 退出码应当安静放过：%v", err)
	}
	cmds, _ := st.Commands("s1")
	if len(cmds) != 1 {
		t.Fatalf("行数变了：%v", cmds)
	}
	if code, _ := cmds[0].Get("exit_code"); code != nil {
		t.Fatalf("nil 不许被写成 0（那就成了假的「成功」）：%v", code)
	}
}

func TestDiscardCommandRemovesThePreLandedRow(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}
	id, err := st.StartCommand("s1", []any{"echo", "hi"}, 1, "auto")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DiscardCommand(id); err != nil {
		t.Fatalf("撤销失败：%v", err)
	}
	if cmds, _ := st.Commands("s1"); len(cmds) != 0 {
		t.Fatalf("撤销之后不该还留着一行：%v", cmds)
	}
}

func TestFinishCommandRecordsTheEndReasonRatherThanStayingOpen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}
	id, err := st.StartCommand("s1", []any{"sleep", "30"}, 1, "auto")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishCommand(id, nil, "timeout"); err != nil {
		t.Fatalf("记结束原因失败：%v", err)
	}
	// 账本里那行还在（"试过"这件事不能丢），退出码仍是 NULL（确实没拿到）。
	all, err := st.Commands("s1")
	if err != nil || len(all) != 1 {
		t.Fatalf("结束之后账本里应当还有这一行：%v %v", all, err)
	}
	if code, _ := all[0].Get("exit_code"); code != nil {
		t.Fatalf("没拿到退出码就还是 NULL，拿到 %v", code)
	}
	open, err := st.OpenCommands("s1")
	if err != nil {
		t.Fatalf("读「还开着」的命令失败：%v", err)
	}
	if len(open) != 0 {
		t.Fatalf("记了 end_reason 的命令不该再算「还开着」，实际读回 %d 条：%v", len(open), open)
	}
}

func TestOpenCommandsOnlyReturnsRowsThatAreStillRunning(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}
	running, err := st.StartCommand("s1", []any{"npm", "run", "dev"}, 1, "auto")
	if err != nil {
		t.Fatal(err)
	}
	finished, err := st.StartCommand("s1", []any{"bash", "-lc", "pnpm build"}, 1, "auto")
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := st.FinishCommand(finished, &zero, ""); err != nil {
		t.Fatal(err)
	}
	open, err := st.OpenCommands("s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 {
		t.Fatalf("只有第一条还在跑，实际读回 %d 条：%v", len(open), open)
	}
	text, _ := open[0].Get("argv")
	if text != `["npm", "run", "dev"]` {
		t.Fatalf("argv 要原样带过去（解析归 deployed 那一层），拿到 %v", text)
	}
	if _, ok := open[0].Get("exit_code"); !ok {
		t.Fatalf("行形状不能变：exit_code 这一格必须在（值为 NULL）")
	}
	_ = running
}
