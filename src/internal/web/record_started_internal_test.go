package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

func startedStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("开库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func startedProfile() *models.ProjectProfile {
	return &models.ProjectProfile{
		Root:         "/proj",
		DeployMethod: "local",
		Stack:        "node",
		Stacks:       []string{"node", "vite"},
	}
}

func startedSession() *LiveSession {
	return NewLiveSession("sstarted001", "/proj", "bringup",
		pyjson.NewObject(), nil, fastTimeoutConfig())
}

func factsOfRow(t *testing.T, row *pyjson.Object, key string) *pyjson.Object {
	t.Helper()
	if row == nil {
		t.Fatalf("没有这一行，取不到 %s", key)
	}
	value, _ := row.Get(key)
	object, _ := value.(*pyjson.Object)
	return object
}

// TestRecordStartedWritesTheRowWhileStillPreparing：准备阶段一开始，库里就必须有这一行。
func TestRecordStartedWritesTheRowWhileStillPreparing(t *testing.T) {
	db := startedStore(t)
	recordStarted(db, startedSession(), startedProfile())

	row, err := db.Get("sstarted001")
	if err != nil {
		t.Fatalf("读库失败: %v", err)
	}
	if row == nil {
		t.Fatal("recordStarted 之后库里必须有这一行 —— 这就是「会话从主库消失」的反证")
	}
	if state := pyTextValue(mustField(t, row, "state")); state != store.InitialState {
		t.Errorf("初始状态应当是 %q，实际 %q", store.InitialState, state)
	}
	if root := pyTextValue(mustField(t, row, "project_root")); root != "/proj" {
		t.Errorf("project_root 应当是 /proj，实际 %q", root)
	}
	facts := factsOfRow(t, row, "facts")
	if facts == nil {
		t.Fatal("准备阶段那一笔也要有 payload（facts）")
	}
	if by := pyTextValue(mustField(t, facts, "started_by")); by != "web" {
		t.Errorf("payload 里应当有 started_by=web，实际 %q", by)
	}
	if stack := pyTextValue(mustField(t, facts, "stack")); stack != "node" {
		t.Errorf("payload 里的 stack 应当是 node，实际 %q", stack)
	}
}

func TestEnsureCreatedKeepsTheLaterFactsWithoutResettingTheRow(t *testing.T) {
	db := startedStore(t)
	recordStarted(db, startedSession(), startedProfile())

	before, err := db.Get("sstarted001")
	if err != nil {
		t.Fatalf("读库失败: %v", err)
	}
	createdAt := pyTextValue(mustField(t, before, "created_at"))

	if err := db.SetState("sstarted001", "EXECUTE", nil); err != nil {
		t.Fatalf("推进状态失败: %v", err)
	}
	if err := db.SetSummary("sstarted001", "已交付：前端起在 8083"); err != nil {
		t.Fatalf("写摘要失败: %v", err)
	}

	if err := db.EnsureCreated("sstarted001", "/proj", "local", pyjson.NewObjectFrom(
		pyjson.F("stack", "node"),
		pyjson.F("env", pyjson.NewObjectFrom(pyjson.F("node", "v22.19.0"))),
	)); err != nil {
		t.Fatalf("第二次建行不该报错（撞 id 是常态）: %v", err)
	}

	after, err := db.Get("sstarted001")
	if err != nil {
		t.Fatalf("读库失败: %v", err)
	}
	if state := pyTextValue(mustField(t, after, "state")); state != "EXECUTE" {
		t.Errorf("state 不许被打回初始态：期望 EXECUTE，实际 %q", state)
	}
	if summary := pyTextValue(mustField(t, after, "summary")); summary != "已交付：前端起在 8083" {
		t.Errorf("summary 不许被抹掉，实际 %q", summary)
	}
	if got := pyTextValue(mustField(t, after, "created_at")); got != createdAt {
		t.Errorf("created_at 不许被改写：%q → %q", createdAt, got)
	}
	facts := factsOfRow(t, after, "facts")
	if facts == nil {
		t.Fatal("后来那份 payload 必须落得下去")
	}
	if _, present := facts.Get("env"); !present {
		t.Errorf("agent 带来的 env 事实丢了：%v", facts.Fields())
	}

	rows, err := db.List(100)
	if err != nil {
		t.Fatalf("列会话失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("同一个 id 只许有一行，实际 %d 行", len(rows))
	}
}

func TestRunSessionRecordsTheSessionBeforePreparationStarts(t *testing.T) {
	raw, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败: %v", err)
	}
	text := string(raw)

	const literal = "recordStarted(db, session, profile)"
	lines := strings.Split(text, "\n")
	at, collect := -1, -1
	hits := 0
	for index, line := range lines {
		if strings.TrimSpace(line) == literal {
			hits++
			if at < 0 {
				at = index
			}
		}
		if collect < 0 && strings.TrimSpace(line) == "facts := opts.CollectEnv()" {
			collect = index
		}
	}
	if hits == 0 {
		t.Fatalf("`internal/web/run.go` 里找不到独立成行的 `%s`", literal)
	}
	if hits != 1 {
		t.Errorf("`%s` 只许出现一次（实际 %d 次：多一处就有两套事实来源）", literal, hits)
	}
	if collect < 0 {
		t.Fatal("`internal/web/run.go` 里找不到独立成行的 `facts := opts.CollectEnv()`")
	}
	if at > collect {
		t.Errorf("`%s`（第 %d 行）必须排在 `facts := opts.CollectEnv()`（第 %d 行）之前 —— 准备阶段一开始就落库", literal, at+1, collect+1)
	}
}

func mustField(t *testing.T, object *pyjson.Object, key string) any {
	t.Helper()
	value, present := object.Get(key)
	if !present {
		t.Fatalf("对象里没有 %q 这一格：%v", key, object.Fields())
	}
	return value
}
