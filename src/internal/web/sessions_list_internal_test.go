package web

import (
	"testing"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

func TestWorkersListReportsDetailWindow(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	home := t.TempDir()
	workers := NewWorkers(home)
	workers.Now = func() time.Time { return now }
	workers.Config = func() map[string]any {
		return map[string]any{"history": map[string]any{"detail_days": "3"}}
	}
	db, err := store.Open(workers.DBPath())
	if err != nil {
		t.Fatalf("开库失败：%v", err)
	}
	fresh := "sfresh00001"
	stale := "sstale00001"
	for _, id := range []string{fresh, stale} {
		if err := db.Create(id, "/proj/"+id, "local", pyjson.NewObjectFrom(
			pyjson.F("stack", "unknown"))); err != nil {
			t.Fatalf("写库行失败：%v", err)
		}
	}
	if err := db.SetState(fresh, "HARVEST", nil); err != nil {
		t.Fatalf("写终态失败：%v", err)
	}
	if err := db.SetState(stale, "HARVEST", nil); err != nil {
		t.Fatalf("写终态失败：%v", err)
	}
	_ = db.Close()
	// updated_at 是"现在"写的（`nowISO`），所以这里直接改库里的时间戳来造"昨天 / 10 天前"。
	raw, err := store.Open(workers.DBPath())
	if err != nil {
		t.Fatalf("二次开库失败：%v", err)
	}
	if _, err := raw.DB().Exec("UPDATE sessions SET updated_at=? WHERE id=?",
		now.Add(-24*time.Hour).Format("2006-01-02T15:04:05+00:00"), fresh); err != nil {
		t.Fatalf("改 updated_at 失败：%v", err)
	}
	if _, err := raw.DB().Exec("UPDATE sessions SET updated_at=? WHERE id=?",
		now.Add(-10*24*time.Hour).Format("2006-01-02T15:04:05+00:00"), stale); err != nil {
		t.Fatalf("改 updated_at 失败：%v", err)
	}
	_ = raw.Close()

	rows, err := workers.List()
	if err != nil {
		t.Fatalf("List 不该失败：%v", err)
	}
	byID := map[string]map[string]any{}
	for _, row := range rows {
		byID[row["id"].(string)] = row
	}
	for _, row := range rows {
		if row["detail_days"] != 3 {
			t.Errorf("%v 的 detail_days = %v，期望 3（设置里的周期）", row["id"], row["detail_days"])
		}
	}
	if byID[fresh]["detail"] != true {
		t.Errorf("昨天结束的会话必须还能打开完整对话（detail=%v）", byID[fresh]["detail"])
	}
	if byID[fresh]["detail_until"] == "" {
		t.Error("保留期内的会话要给出到期时刻（界面要说清哪天变成回放）")
	}
	if byID[stale]["detail"] != false || byID[stale]["detail_until"] != "" {
		t.Errorf("10 天前结束的会话已过 3 天保留期，应当 detail=false / until=空，实际 %v / %v",
			byID[stale]["detail"], byID[stale]["detail_until"])
	}

	workers.Config = func() map[string]any {
		return map[string]any{"history": map[string]any{"detail_days": "14"}}
	}
	rows, err = workers.List()
	if err != nil {
		t.Fatalf("List 不该失败：%v", err)
	}
	for _, row := range rows {
		if row["id"] == stale && row["detail"] != true {
			t.Errorf("周期改成 14 天后，10 天前结束的会话应当还在保留期内，实际 %v", row["detail"])
		}
	}
}

func liveInMemory(workers *Workers, id string) *LiveSession {
	session := NewLiveSession(id, "/proj/"+id, "bringup", pyjson.NewObject(), nil, map[string]any{})
	workers.mu.Lock()
	workers.items[id] = session
	workers.order = append(workers.order, id)
	workers.mu.Unlock()
	return session
}

func TestWorkersListCountsOnlyRowsFromDB(t *testing.T) {
	home := t.TempDir()
	workers := NewWorkers(home)
	liveInMemory(workers, "slive000001")

	rows, err := workers.List()
	if err != nil {
		t.Fatalf("List 不该失败：%v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("还没有库行时 List 必须回空（库行才是它的主表），实际 %d 行：%v\n"+
			"⚠ 如果这里被改成\"并上内存里的活会话\"，界面那套本地占位行（markLocalSession）"+
			"与本节的口径必须同步改，否则同一个会话会出现两行", len(rows), rows)
	}
	if session, present := workers.Get("slive000001"); !present || session.Done() {
		t.Fatalf("前提不成立：内存里应当有一条**没结束**的活会话（present=%v）", present)
	}
}

func TestWorkersListReportsRunningFromLiveTable(t *testing.T) {
	home := t.TempDir()
	workers := NewWorkers(home)

	db, err := store.Open(workers.DBPath())
	if err != nil {
		t.Fatalf("开库失败：%v", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Create("srunning001", "/proj/a", "local", pyjson.NewObjectFrom(
		pyjson.F("stack", "unknown"), pyjson.F("env", pyjson.NewObject()))); err != nil {
		t.Fatalf("写库行失败：%v", err)
	}

	rows, err := workers.List()
	if err != nil {
		t.Fatalf("List 不该失败：%v", err)
	}
	if len(rows) != 1 || rows[0]["running"] != false {
		t.Fatalf("重启后（内存无活会话）这一行必须 running=false，实际 %v", rows)
	}

	session := liveInMemory(workers, "srunning001")
	rows, err = workers.List()
	if err != nil {
		t.Fatalf("List 不该失败：%v", err)
	}
	if len(rows) != 1 || rows[0]["running"] != true {
		t.Fatalf("内存里活着时这一行必须 running=true，实际 %v", rows)
	}

	session.Finish(pyjson.NewObjectFrom(pyjson.F("state", "HARVEST")))
	if err := db.SetState("srunning001", "HARVEST", nil); err != nil {
		t.Fatalf("写终态失败：%v", err)
	}
	rows, err = workers.List()
	if err != nil {
		t.Fatalf("List 不该失败：%v", err)
	}
	if len(rows) != 1 || rows[0]["running"] != false {
		t.Fatalf("会话结束后这一行必须 running=false（归历史），实际 %v", rows)
	}
	if rows[0]["state"] != "HARVEST" {
		t.Fatalf("库行里的 state 要如实带出来（左侧那行读它），实际 %v", rows[0]["state"])
	}
}
