package store_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

// 金标覆盖"参考实现观测到的行为"；这里补**边界与不变量**。

func TestOpenIsIdempotentAndCreatesDirs(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "nested", "dir", "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	// 再开一次：不能因为"表已存在"报错，数据还在
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	rec, err := st2.Get("s1")
	if err != nil || rec == nil {
		t.Fatalf("重开后读不到会话：%v %v", rec, err)
	}
}

func TestOpenMigratesLegacySchema(t *testing.T) {
	// 造一个"老库"：只有 sessions 基础列（没有 tokens）、commands、patches（没有 diff）。
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	legacy := `
CREATE TABLE sessions (id TEXT PRIMARY KEY, state TEXT NOT NULL, project_root TEXT NOT NULL,
    deploy_method TEXT, iteration INTEGER DEFAULT 0, summary TEXT, payload TEXT,
    created_at TEXT, updated_at TEXT);
CREATE TABLE commands (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, argv TEXT,
    tier INTEGER, approval TEXT, exit_code INTEGER, ts TEXT);
CREATE TABLE patches (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, path TEXT,
    approved INTEGER, ts TEXT);
INSERT INTO sessions (id, state, project_root, deploy_method, created_at, updated_at)
    VALUES ('old', 'DIAGNOSE', '/tmp/old', 'local', '2026-01-01T00:00:00+00:00', '2026-01-01T00:00:00+00:00');
`
	if _, err := raw.Exec(legacy); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("打开老库应当自动迁移而不是报错：%v", err)
	}
	defer st.Close()

	digest, err := st.SchemaDigest()
	if err != nil {
		t.Fatal(err)
	}
	sessions, _ := digest.Get("sessions")
	patches, _ := digest.Get("patches")
	if !hasColumn(t, sessions, "tokens") {
		t.Error("sessions 少了迁移列 tokens")
	}
	if !hasColumn(t, patches, "diff") {
		t.Error("patches 少了迁移列 diff")
	}
	// 老数据还在，而且读得出来
	rec, err := st.Get("old")
	if err != nil || rec == nil {
		t.Fatalf("迁移后老会话读不到：%v %v", rec, err)
	}
	// tokens 由迁移补上 → NULL（Python 侧同样是 None）
	if value, _ := rec.Get("tokens"); value != nil {
		t.Errorf("迁移来的 tokens 应是 NULL，拿到 %v", value)
	}
}

func hasColumn(t *testing.T, table any, name string) bool {
	t.Helper()
	obj, _ := table.(*pyjson.Object)
	if obj == nil {
		t.Fatalf("schema 里没有这张表")
	}
	cols, _ := obj.Get("columns")
	rows, _ := cols.([]any)
	for _, row := range rows {
		fields, _ := row.([]any)
		if len(fields) > 1 {
			if columnName, _ := fields[1].(string); columnName == name {
				return true
			}
		}
	}
	return false
}

func TestSetSummaryTruncatesByRunes(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}
	// 2500 个中文字 = 7500 字节；Python 的 summary[:2000] 按**字符**截断 → 2000 字
	if err := st.SetSummary("s1", strings.Repeat("中", 2500)); err != nil {
		t.Fatal(err)
	}
	var summary string
	if err := st.DB().QueryRow("SELECT summary FROM sessions WHERE id='s1'").Scan(&summary); err != nil {
		t.Fatal(err)
	}
	if got := len([]rune(summary)); got != 2000 {
		t.Fatalf("截断后应当是 2000 字，拿到 %d 字（%d 字节）", got, len(summary))
	}
}

func TestPayloadJSONStyleMatchesPython(t *testing.T) {
	// `json.dumps(ensure_ascii=False, separators=(", ", ": "))`：键序保留 + 逗号后空格 + 中文原样
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	payload := pyjson.NewObjectFrom(
		pyjson.F("stack", "java"),
		pyjson.F("中文键", "值"),
		pyjson.F("port", 8080),
	)
	if err := st.Create("s1", "/tmp/p", "local", payload); err != nil {
		t.Fatal(err)
	}
	var text string
	if err := st.DB().QueryRow("SELECT payload FROM sessions WHERE id='s1'").Scan(&text); err != nil {
		t.Fatal(err)
	}
	want := `{"stack": "java", "中文键": "值", "port": 8080}`
	if text != want {
		t.Fatalf("payload 文本不是 Python 风格\n  want %s\n  got  %s", want, text)
	}
}

func TestBrokenPayloadDropsFactsAndStackKeys(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObjectFrom(pyjson.F("stack", "ok"))); err != nil {
		t.Fatal(err)
	}
	if err := st.ExecRaw("UPDATE sessions SET payload='{oops' WHERE id='s1'"); err != nil {
		t.Fatal(err)
	}
	rec, err := st.Get("s1")
	if err != nil || rec == nil {
		t.Fatal(err)
	}
	if _, ok := rec.Get("facts"); ok {
		t.Error("坏 payload 时不该有 facts 键（与 Python 一致）")
	}
	if _, ok := rec.Get("stack"); ok {
		t.Error("坏 payload 时不该有 stack 键（与 Python 一致）")
	}
	// 但 list 里 stack 是 ""（Python 在 list 里总是写 stack 键）
	list, err := st.List(10)
	if err != nil || len(list) != 1 {
		t.Fatalf("list 失败：%v %v", list, err)
	}
	stack, ok := list[0].Get("stack")
	if !ok || stack != "" {
		t.Fatalf("list 的 stack 应当是空串，拿到 %v（存在=%v）", stack, ok)
	}
}

func TestDeleteCascadesAuditRows(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}
	exit := 0
	if err := st.AddCommand("s1", []any{"echo", "hi"}, 1, "auto", &exit); err != nil {
		t.Fatal(err)
	}
	if err := st.AddPatch("s1", "a.py", true, "diff"); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete("s1"); err != nil {
		t.Fatal(err)
	}
	if rec, _ := st.Get("s1"); rec != nil {
		t.Error("删除后不该还能读到会话")
	}
	if cmds, _ := st.Commands("s1"); len(cmds) != 0 {
		t.Errorf("删除后命令审计还在：%v", cmds)
	}
	if patches, _ := st.Patches("s1"); len(patches) != 0 {
		t.Errorf("删除后补丁审计还在：%v", patches)
	}
}

func TestGetMissingReturnsNil(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec, err := st.Get("nope")
	if err != nil {
		t.Fatal(err)
	}
	if rec != nil {
		t.Fatalf("不存在的会话应当返回 nil，拿到 %v", rec)
	}
}

func TestCommandsAndPatchesRoundTrip(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local", pyjson.NewObject()); err != nil {
		t.Fatal(err)
	}
	if err := st.AddCommand("s1", []any{"docker", "compose", "up", "-d"}, 1, "auto", nil); err != nil {
		t.Fatal(err)
	}
	cmds, err := st.Commands("s1")
	if err != nil || len(cmds) != 1 {
		t.Fatalf("commands：%v %v", cmds, err)
	}
	argv, _ := cmds[0].Get("argv")
	if argv != `["docker", "compose", "up", "-d"]` {
		t.Fatalf("argv 文本不是 Python 风格：%v", argv)
	}
	if code, _ := cmds[0].Get("exit_code"); code != nil {
		t.Fatalf("NULL exit_code 应当是 nil，拿到 %v", code)
	}
	if err := st.AddPatch("s1", "docker-compose.yml", true, "x"); err != nil {
		t.Fatal(err)
	}
	patches, err := st.Patches("s1")
	if err != nil || len(patches) != 1 {
		t.Fatalf("patches：%v %v", patches, err)
	}
	if approved, _ := patches[0].Get("approved"); approved != int64(1) {
		t.Fatalf("approved 应当是 1，拿到 %v", approved)
	}
}

func TestDurationTextEdges(t *testing.T) {
	cases := []struct {
		created, updated, want string
	}{
		{"2026-09-18T10:00:00+00:00", "2026-09-18T10:00:00+00:00", "0s"},
		{"2026-09-18T10:00:00+00:00", "2026-09-18T10:00:59+00:00", "59s"},
		{"2026-09-18T10:00:00+00:00", "2026-09-18T10:01:00+00:00", "1m00s"},
		{"2026-09-18T10:00:00+00:00", "2026-09-18T11:00:00+00:00", "1h00m"},
		{"2026-09-18T11:00:00+00:00", "2026-09-18T10:00:00+00:00", "0s"},
		{"", "", "—"},
		{"nonsense", "also", "—"},
	}
	for _, c := range cases {
		if got := store.DurationText(c.created, c.updated); got != c.want {
			t.Errorf("DurationText(%q,%q) = %q，期望 %q", c.created, c.updated, got, c.want)
		}
	}
}

func TestSetProjectFactsDropsEmptyAndKeepsZero(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Create("s1", "/tmp/p", "local",
		pyjson.NewObjectFrom(pyjson.F("stack", "java"), pyjson.F("port", 8080))); err != nil {
		t.Fatal(err)
	}
	facts := pyjson.NewObjectFrom(
		pyjson.F("stack", "go"),
		pyjson.F("empty", ""),
		pyjson.F("nil", nil),
		pyjson.F("zero", 0),
		pyjson.F("false", false),
	)
	if err := st.SetProjectFacts("s1", facts); err != nil {
		t.Fatal(err)
	}
	got, err := st.ProjectFacts("s1")
	if err != nil {
		t.Fatal(err)
	}
	if stack, _ := got.Get("stack"); stack != "go" {
		t.Errorf("stack 应当被覆盖成 go，拿到 %v", stack)
	}
	if _, ok := got.Get("empty"); ok {
		t.Error("空串事实应当被丢掉")
	}
	if _, ok := got.Get("nil"); ok {
		t.Error("null 事实应当被丢掉")
	}
	// 0 / false 是**有值**（Python 的 `v not in (None, "")` 对 0 为真）。
	// 注意：读回来的是 `json.Number`（保精度），所以按**规范化文本**比较而不是 Go 具体类型。
	if zero, ok := got.Get("zero"); !ok || pyjson.CanonicalString(zero) != "0" {
		t.Errorf("0 应当保留，拿到 %v（存在=%v）", zero, ok)
	}
	if flag, ok := got.Get("false"); !ok || flag != false {
		t.Errorf("false 应当保留，拿到 %v（存在=%v）", flag, ok)
	}
	if _, ok := got.Get("facts_updated_at"); !ok {
		t.Error("应当补 facts_updated_at")
	}
	if port, _ := got.Get("port"); pyjson.CanonicalString(port) != "8080" {
		t.Errorf("原有 payload 键应当保留，port=%v", port)
	}
	_ = os.Getpid
}
