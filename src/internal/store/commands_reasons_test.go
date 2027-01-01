package store_test

import (
	"path/filepath"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

func TestCommandsWithReasonsCarriesTheSixthKey(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}

	timedOut, err := st.StartCommand("s1", []any{"sleep", "30"}, 1, "auto")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishCommand(timedOut, nil, "timeout"); err != nil {
		t.Fatal(err)
	}
	done, err := st.StartCommand("s1", []any{"echo", "hi"}, 1, "auto")
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := st.FinishCommand(done, &zero, ""); err != nil {
		t.Fatal(err)
	}

	rows, err := st.CommandsWithReasons("s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("s1 有 2 条命令，读回来 %d 条", len(rows))
	}
	keys := make([]string, 0, len(rows[0].Fields()))
	for _, field := range rows[0].Fields() {
		keys = append(keys, field.Key)
	}
	if len(keys) != 6 || keys[5] != "end_reason" {
		t.Fatalf("六键行应当是 [argv tier approval exit_code ts end_reason]，实际 %v", keys)
	}
	if reason, _ := rows[0].Get("end_reason"); reason != "timeout" {
		t.Fatalf("超时那条的 end_reason 应当是 timeout，实际 %v", reason)
	}
	if code, _ := rows[0].Get("exit_code"); code != nil {
		t.Fatalf("没拿到退出码就该是 NULL（报告靠 end_reason 说话），实际 %v", code)
	}
	if reason, ok := rows[1].Get("end_reason"); !ok || reason != nil {
		t.Fatalf("正常结束那条不该有 end_reason，实际 %v（存在=%v）", reason, ok)
	}
}

func TestCommandsKeepsTheFiveKeyShape(t *testing.T) {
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
		t.Fatal(err)
	}
	rows, err := st.Commands("s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("应当恰好 1 条，实际 %d", len(rows))
	}
	if _, ok := rows[0].Get("end_reason"); ok {
		t.Fatal("五键行里多出 end_reason —— 那是跟参考实现共用的契约，多一键就分叉了")
	}
}
