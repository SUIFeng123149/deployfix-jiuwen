package agent

import (
	"path/filepath"
	"testing"

	"deployfix/src/internal/pyjson"
)

// TestStoreAdapterCreateIsIdempotent 是 v0.56.99「审计链」在 agent 侧的接线判据。
//
// 会话行在**准备阶段一开始**就已经由 `web.recordStarted` 写过（走 `store.EnsureCreated`），
// 而 `agent.Run` 的第一句仍然是同一个 `Create`（同一个 id）⇒ 撞上是常态，不是错误；
// 撞上时 agent 带来的 payload（`stack` + `env`）必须仍然落地，
// 已经推进过的 `state` 与已经写好的 `summary` 不许被打回（那会让一次跑了一半的会话
// 看起来"从未开始"，正是被审计会话 se10b382021 的 ⑫ 条要治的断档）。
func TestStoreAdapterCreateIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.db")
	warnings := []string{}
	adapter := &storeAdapter{
		pathOf: func() string { return path },
		warn:   func(text string) { warnings = append(warnings, text) },
	}

	// 第一笔：准备阶段（web 侧的形状）。
	adapter.Create("s1", "/proj", "local", pyjson.NewObjectFrom(pyjson.F("started_by", "web")))
	adapter.SetState("s1", "EXECUTE", nil)
	adapter.SetSummary("s1", "已交付：前端起在 8083")

	// 第二笔：`agent.Run` 的第一句（同一个 id）。
	adapter.Create("s1", "/proj", "local", pyjson.NewObjectFrom(
		pyjson.F("stack", "node"),
		pyjson.F("env", pyjson.NewObjectFrom(pyjson.F("node", "v22.19.0"))),
	))

	if len(warnings) != 0 {
		t.Errorf("撞上同一个 id 不该报警（会话照样在跑）: %v", warnings)
	}
	db := adapter.handle()
	if db == nil {
		t.Fatal("适配器没拿到库句柄")
	}
	defer func() { _ = db.Close() }()
	row, err := db.Get("s1")
	if err != nil {
		t.Fatalf("读库失败: %v", err)
	}
	if row == nil {
		t.Fatal("这一行必须还在（审计链的反证）")
	}
	if state := textOfField(t, row, "state"); state != "EXECUTE" {
		t.Errorf("state 不许被打回初始态：期望 EXECUTE，实际 %q", state)
	}
	if summary := textOfField(t, row, "summary"); summary != "已交付：前端起在 8083" {
		t.Errorf("summary 不许被抹掉，实际 %q", summary)
	}
	value, _ := row.Get("facts")
	facts, _ := value.(*pyjson.Object)
	if facts == nil {
		t.Fatal("agent 带来的 payload 必须落得下去（facts）")
	}
	if _, present := facts.Get("env"); !present {
		t.Errorf("agent 带来的 env 事实丢了：%v", facts.Fields())
	}
}

func textOfField(t *testing.T, row *pyjson.Object, key string) string {
	t.Helper()
	value, present := row.Get(key)
	if !present {
		t.Fatalf("对象里没有 %q 这一格：%v", key, row.Fields())
	}
	text, _ := value.(string)
	return text
}
