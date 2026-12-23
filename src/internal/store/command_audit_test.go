package store_test

import (
	"path/filepath"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

// v0.56.164（`CURRENT.md` 下一轮候选 ⑪）：命令**开跑那一刻**就要有一行账，
// 否则卡住 / 零输出的命令在库里根本不存在 —— 事后看会话像是什么都没做。
//
// `exit_code` 为 NULL 在 `internal/deployed/lifecycle.go` 里的既有含义是
// "会话结束时还在跑"，所以"预落一行 + 结束回填"不需要改表结构。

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

// FinishCommand(nil) 是**故意的空操作**：错误路径今天写的就是 NULL，
// 本轮保守不动（改成 0 等于凭空宣布"命令成功退出"）。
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

// DiscardCommand：命令根本没起来（闸门关着）⇒ 撤掉那行，
// 留一条 NULL 就是凭空说"它还在跑"，比没有更糟。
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

// v0.56.171（`CURRENT.md` 下一轮候选 ④）：`exit_code` 为 NULL 从今往后**只有一个意思** ——
// 「这条命令还在跑」。之前超时 / 空闲切断 / 用户中止 / 起不来这四条路也写 NULL，
// 于是死掉的命令在 `SessionOpenCommands` 眼里全是常驻服务，点一下「启动」就重拉一遍。
// 现在那四条路写 `end_reason`（值见 `tools.EndReason*`），`exit_code` 仍是 NULL；
// 「还开着」的判据变成**两个条件**，且落在 SQL 里。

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
	// 但「还开着」的读面必须看不见它了 —— 否则点「启动」会把死命令再拉一遍。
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
