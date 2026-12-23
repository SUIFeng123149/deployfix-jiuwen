package web

// v0.56.98：`sessionCommandsReader` 是 `deployed.Env.CommandsFn` 的生产装配那一段
// （参考实现 `deployed.session_open_commands(session_id, store=None)` 里"自己开库"的对位）。
//
// 这一条判据只钉**折形状**这一件事（真实 sqlite、真实 `store.OpenCommands`）：
//
//   - `argv` 必须是**JSON 文本原样**（解析归 `deployed.SessionOpenCommands`，
//     折两次会把"解不开的行跳过"那条判据从 `deployed` 域挪到本层）；
//   - `exit_code` 是 NULL 时必须是 nil（`SessionOpenCommands` 靠 `!= nil` 判
//     "这条命令早已结束"）。
//
// v0.56.171：这一层改成只读**还开着**的那几行（`store.OpenCommands`）。以前读全量、
// 全靠调用方那个 `exit_code != nil` 守卫 —— 下游是「启动」按钮，多回一条已结束的命令
// 就会把一条死命令重新拉起来，所以判据必须落在 SQL 里，而不是靠调用方纪律。
//
// "接上了没有"那一条在 `commands_wiring_test.go`（真 `web.Build` + 真 HTTP 动作面）。

import (
	"path/filepath"
	"testing"

	"deployfix/src/internal/store"
)

// TestSessionCommandsReaderShape：真库读回来的 `argv` 不解析、`exit_code` 保留 NULL，
// 且**只回还开着的那几行** —— 拿到退出码的、只知道为什么没拿到退出码的，都不算开着。
func TestSessionCommandsReaderShape(t *testing.T) {
	home := t.TempDir()
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		t.Fatalf("开会话库失败：%v", err)
	}
	defer func() { _ = db.Close() }()

	// ① 还在跑：口令没回填，退出码与原因都是 NULL。
	if _, err := db.StartCommand("s1", []any{"npm", "run", "dev"}, 1, "auto"); err != nil {
		t.Fatalf("写命令失败：%v", err)
	}
	// ② 正常结束：有退出码。
	finishedID, err := db.StartCommand("s1", []any{"bash", "-lc", "pnpm build"}, 1, "auto")
	if err != nil {
		t.Fatalf("写命令失败：%v", err)
	}
	zero := 0
	if err := db.FinishCommand(finishedID, &zero, ""); err != nil {
		t.Fatalf("回填退出码失败：%v", err)
	}
	// ③ 结束了但没拿到退出码（v0.56.171 的四条路之一）：退出码仍是 NULL，原因有值。
	//    这一条最容易漏 —— 只看 `exit_code IS NULL` 会把「超时的命令」当成「还在跑」。
	timedOutID, err := db.StartCommand("s1", []any{"bash", "-lc", "sleep 30"}, 1, "auto")
	if err != nil {
		t.Fatalf("写命令失败：%v", err)
	}
	if err := db.FinishCommand(timedOutID, nil, "timeout"); err != nil {
		t.Fatalf("记结束原因失败：%v", err)
	}
	// 另一个会话：用来验会话隔离，也应该是「开着」。
	if _, err := db.StartCommand("s2", []any{"other"}, 1, "auto"); err != nil {
		t.Fatalf("写命令失败：%v", err)
	}

	read := sessionCommandsReader(db)
	if read == nil {
		t.Fatal("接了库句柄就必须给出一份读面（nil 会让 SessionOpenCommands 直接回空表）")
	}
	rows, err := read("s1")
	if err != nil {
		t.Fatalf("读命令失败：%v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("s1 只有 1 条还开着，读回来 %d 条（拿到退出码的、有结束原因的都不算开着）：%v", len(rows), rows)
	}
	argv, ok := rows[0]["argv"].(string)
	if !ok {
		t.Fatalf("argv 必须是 JSON 文本（string），实际 %T：%v", rows[0]["argv"], rows[0]["argv"])
	}
	// 空格形状由 `pyjson.Serialize` 决定（与 Python `json.dumps` 一致），本层一个字都不改。
	if want := `["npm", "run", "dev"]`; argv != want {
		t.Errorf("argv 必须原样带过去（解析归 deployed 那一层）：想要 %q，实际 %q", want, argv)
	}
	if value, present := rows[0]["exit_code"]; !present || value != nil {
		t.Errorf("还开着的那行 exit_code 必须是 nil 且键要在（`!= nil` 是「早已结束」的判据），实际 present=%v 值=%#v",
			present, value)
	}

	// 会话隔离：s2 的命令不许混进 s1。
	other, err := read("s2")
	if err != nil {
		t.Fatalf("读命令失败：%v", err)
	}
	if len(other) != 1 {
		t.Fatalf("s2 只有 1 条开着的命令，读回来 %d 条：%v", len(other), other)
	}
}

// TestSessionCommandsReaderWithoutStoreIsNil：没接会话库 ⇒ 这一格**不接**（保持 nil）。
//
// 不接的理由：`SessionOpenCommands` 进门第一句就是 `env.CommandsFn == nil → 空表`，
// 老行为逐字节不变；**绝不在这里兜底造命令**（读不到就如实读不到）。
func TestSessionCommandsReaderWithoutStoreIsNil(t *testing.T) {
	if read := sessionCommandsReader(nil); read != nil {
		t.Error("没接会话库时必须保持 nil（不许兜底：兜底就等于凭空猜启动命令）")
	}
}
