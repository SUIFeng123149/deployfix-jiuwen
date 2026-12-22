package web

// v0.56.68（用户第 1 条）**服务端口径的坐实**。
//
// 背景（实测，不是推测）：界面侧栏「进行中」那一栏是 `GET /api/sessions` 的 `running` 字段决定的，
// 而 `Workers.List`（`sessions.go:250-280`）的主表是 **`db.List(50)`** —— `running` 只是**在库行之上
// 现算**的一格（`w.Get(id) && !Done()`）。于是有一条**只能靠界面兜住**的缝：
//
//	刚 `Spawn` 出来的会话在内存里活着，可库行要等 Agent 循环进门才写
//	（`internal/agent/agent.go:267` 的 `Store.Create`），它前面还压着 `PrepareProject` /
//	`CollectEnv` / 依赖编排 / bringup 自检（`internal/web/run.go:151-229`）——**可能几十秒**。
//	这段时间 `List()` 里**根本没有这条会话**（用户报的「部署过程中左侧没有进行中的会话」）。
//
// 这一步是**登记缺陷 B5**（这一段今天零金标覆盖：`golden/**` 里 `"fn":"list"` 只出现在 `deployed` 域）。
// 口径选了 A（§3.2 「A+B 一起做」，§5 Q5）：**"进行中" = "我刚起的那个会话"**，由界面本地钉一行
// （`index.html::markLocalSession` + `SESSION_LIST_POLL_MS` 轻节拍 + `session_created` 事件），
// **不**给服务端新造一种"库外行"的形状（那要动 `LiveSession` 的字段与冻结的 Python 参考分叉）。
//
// 所以这里钉死的就是这条分工：
//   - 库行在 → `running` 必须如实（活会话 ⇒ true，`Done()` 之后 ⇒ false）；
//   - 库行不在 → `List()` **不**自己造行（界面负责），这条不许被"顺手加进去"而不改界面/守卫。

import (
	"testing"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
)

// v0.56.184（用户第 3 条）：**会话结束后不要马上变成回放态** —— 保留期由
// `history.detail_days` 决定（默认 7 天），服务端在列表里现算三格：
// `detail_days`（当前周期）/ `detail`（还能不能打开完整对话）/ `detail_until`（到期时刻）。
//
// 用户原话：「会话不要完成后马上变成那种回放状态，设置一个可供自行选择的周期比如说3天，7天
// 之类的再变为那种压缩后的回放状态」。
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
	// 一条昨天结束、一条 10 天前结束（都走生产写面 `SetState` ⇒ updated_at 现写）。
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

	// 周期改成 14 天 ⇒ 同一条会话立刻回到"完整对话"（设置页改完不用重启）。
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

// liveInMemory 把一条活会话放进 `Workers` 的内存表（复刻 `Spawn` 的那一步：入表 + order）。
func liveInMemory(workers *Workers, id string) *LiveSession {
	session := NewLiveSession(id, "/proj/"+id, "bringup", pyjson.NewObject(), nil, map[string]any{})
	workers.mu.Lock()
	workers.items[id] = session
	workers.order = append(workers.order, id)
	workers.mu.Unlock()
	return session
}

// TestWorkersListCountsOnlyRowsFromDB：内存里的活会话**不会**凭空出现在 `List()` 里
// —— 这正是"部署刚开始几十秒看不到进行中会话"的那条缝，界面用本地占位行补（见 `index.html`）。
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

// TestWorkersListReportsRunningFromLiveTable：库行在的时候，`running` 必须如实反映内存表
// （活会话 ⇒ true；`Finish` 之后 ⇒ false，并且它就该归到"历史"那一栏去）。
func TestWorkersListReportsRunningFromLiveTable(t *testing.T) {
	home := t.TempDir()
	workers := NewWorkers(home)

	// 库行走**生产写面**（`store.Create`，与 Agent 循环进门那一步同一入口），不手写 SQL。
	db, err := store.Open(workers.DBPath())
	if err != nil {
		t.Fatalf("开库失败：%v", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Create("srunning001", "/proj/a", "local", pyjson.NewObjectFrom(
		pyjson.F("stack", "unknown"), pyjson.F("env", pyjson.NewObject()))); err != nil {
		t.Fatalf("写库行失败：%v", err)
	}

	// ① 只有库行、内存里没有活会话 ⇒ running=false（进程重启之后的正常形态）
	rows, err := workers.List()
	if err != nil {
		t.Fatalf("List 不该失败：%v", err)
	}
	if len(rows) != 1 || rows[0]["running"] != false {
		t.Fatalf("重启后（内存无活会话）这一行必须 running=false，实际 %v", rows)
	}

	// ② 内存里也有这条活会话 ⇒ running=true（界面靠这一格把它放进「进行中」）
	session := liveInMemory(workers, "srunning001")
	rows, err = workers.List()
	if err != nil {
		t.Fatalf("List 不该失败：%v", err)
	}
	if len(rows) != 1 || rows[0]["running"] != true {
		t.Fatalf("内存里活着时这一行必须 running=true，实际 %v", rows)
	}

	// ③ 会话结束（`Finish` = Agent 跑完那一刀）⇒ running=false，界面应当把它挪进「历史」
	session.Finish(pyjson.NewObjectFrom(pyjson.F("state", "HARVEST")))
	// 终态那一格由 Agent 循环写库（`store.SetState`），这里走同一入口把它写上：
	// `List` 只是**如实转述库行**，不许自己按内存状态改写 state。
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
