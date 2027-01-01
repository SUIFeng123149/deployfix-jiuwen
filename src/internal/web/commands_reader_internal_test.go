package web

import (
	"path/filepath"
	"testing"

	"deployfix/src/internal/store"
)

func TestSessionCommandsReaderShape(t *testing.T) {
	home := t.TempDir()
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		t.Fatalf("开会话库失败：%v", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.StartCommand("s1", []any{"npm", "run", "dev"}, 1, "auto"); err != nil {
		t.Fatalf("写命令失败：%v", err)
	}
	finishedID, err := db.StartCommand("s1", []any{"bash", "-lc", "pnpm build"}, 1, "auto")
	if err != nil {
		t.Fatalf("写命令失败：%v", err)
	}
	zero := 0
	if err := db.FinishCommand(finishedID, &zero, ""); err != nil {
		t.Fatalf("回填退出码失败：%v", err)
	}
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

func TestSessionCommandsReaderWithoutStoreIsNil(t *testing.T) {
	if read := sessionCommandsReader(nil); read != nil {
		t.Error("没接会话库时必须保持 nil（不许兜底：兜底就等于凭空猜启动命令）")
	}
}
