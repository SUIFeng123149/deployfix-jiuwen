package gc_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"deployfix/src/internal/gc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sessionstate"
	"deployfix/src/internal/store"
)

// 终态集合：漏一个就是"这类会话永远不回收"，多一个就是"运行中的被删"。
//
// v0.56.126：判据搬到 `internal/sessionstate`（R4 的唯一词表），这里验的是**接线**——
// `gc.Recyclable` 必须与那张词表同口径（搬走之后最容易留下的就是他留一份 set）。
func TestRecyclableStates(t *testing.T) {
	for _, state := range []string{"HARVEST", "ESCALATE", "SUCCESS", "CANCELLED", "ERROR", "BLOCKED"} {
		if !gc.Recyclable(state) {
			t.Errorf("%s 应为可回收终态（v0.42.0 起 BLOCKED 也在内）", state)
		}
		if !sessionstate.Terminal(state) {
			t.Errorf("%s 在 sessionstate 里也必须是终态", state)
		}
	}
	for _, state := range []string{"DIAGNOSE", "PLAN", "EXECUTE", "VERIFY", "APPROVE", ""} {
		if gc.Recyclable(state) {
			t.Errorf("%s 不是终态，**绝不能**回收", state)
		}
	}
}

// bg_pids.json 的读写往返 + Python `json.dumps` 的字节形状（有空格、无尾换行）。
func TestWriteReadBGPIDsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	gc.WriteBGPIDs(dir, []int{4321, 4322})
	raw, err := os.ReadFile(filepath.Join(dir, "bg_pids.json"))
	if err != nil {
		t.Fatalf("读 bg_pids.json 失败：%v", err)
	}
	if got, want := string(raw), `{"pids": [4321, 4322]}`; got != want {
		t.Fatalf("字节形状不符：%q != %q", got, want)
	}
	if got := gc.ReadBGPIDs(dir); len(got) != 2 || got[0] != 4321 || got[1] != 4322 {
		t.Fatalf("往返丢了 pid：%v", got)
	}

	gc.WriteBGPIDs(dir, nil)
	if got := gc.ReadBGPIDs(dir); len(got) != 0 {
		t.Fatalf("空清单应为空：%v", got)
	}
}

// 兜底登记（v0.8.17）：kill -9 没走 finally 时，日志文件名就是登记册。
func TestBGPIDsFromLogs(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		t.Fatalf("建 logs 失败：%v", err)
	}
	for _, name := range []string{
		"bg-java-4321-1758180000.log", "bg-npm-4322-1.log",
		"unrelated.log", "bg-noid.log", "bg-trailing-9-1.log.bak", "bg-x-8-1.txt",
	} {
		if err := os.WriteFile(filepath.Join(dir, "logs", name), nil, 0o644); err != nil {
			t.Fatalf("写日志名 %s 失败：%v", name, err)
		}
	}
	// 目录（不是文件）也要算：Python 侧 `glob("bg-*.log")` 不区分文件与目录，
	// 所以 `bg-dir-999-1.log` 这个**目录**在两侧都会贡献 pid 999。
	if err := os.MkdirAll(filepath.Join(dir, "logs", "bg-dir-999-1.log"), 0o755); err != nil {
		t.Fatalf("建同名目录失败：%v", err)
	}
	found := map[int]bool{}
	for _, pid := range gc.BGPIDsFromLogs(dir) {
		found[pid] = true
	}
	want := map[int]bool{4321: true, 4322: true, 999: true}
	if len(found) != len(want) {
		t.Fatalf("反推的 pid 集合不符：%v（要 %v）", found, want)
	}
	for pid := range want {
		if !found[pid] {
			t.Errorf("漏了 pid %d", pid)
		}
	}
	if got := gc.BGPIDsFromLogs(filepath.Join(dir, "not-there")); len(got) != 0 {
		t.Errorf("没有 logs 目录应返回空：%v", got)
	}
}

// **防 pid 复用误杀**（v0.8.16 的历史事故）：日志里没有对应 argv 的登记 → 绝不发终止。
func TestKillPIDsRefusesUnverifiedProcess(t *testing.T) {
	sessionDir := filepath.Join(t.TempDir(), "s")
	if err := os.MkdirAll(filepath.Join(sessionDir, "logs"), 0o755); err != nil {
		t.Fatalf("建 logs 失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(sessionDir, "logs", "bg--usr-bin-java-4321-1.log"),
		nil, 0o644); err != nil {
		t.Fatalf("写日志失败：%v", err)
	}
	killed := []int{}
	deps := gc.Deps{
		NativeWindows: false,
		PidAlive:      func(pid int) bool { return true }, // 两个 pid 都"存在"
		KillPID:       func(pid int) bool { killed = append(killed, pid); return true },
		CmdlineFirst: func(pid int) string {
			if pid == 4321 {
				return "/usr/bin/java"
			}
			return "/usr/bin/nginx" // 复用者：日志里没有它的登记
		},
	}
	result := gc.KillPIDs(deps, []int{4321, 4322}, sessionDir)
	if !result[4321] {
		t.Errorf("可校验且对应得上 → 应终止")
	}
	if result[4322] {
		t.Errorf("对应不上（疑似 pid 复用）→ 必须保守跳过")
	}
	if len(killed) != 1 || killed[0] != 4321 {
		t.Fatalf("只有 4321 能被真的终止，实际：%v", killed)
	}
}

// 端到端（真 sqlite + 真目录）：`*store.Store` 天然满足 SessionLister，
// 超期终态会话连行带目录一起回收，运行中的一根汗毛都不动。
func TestPruneSessionsWithRealStore(t *testing.T) {
	home := t.TempDir()
	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		t.Fatalf("开库失败：%v", err)
	}
	defer db.Close()

	sessionsDir := filepath.Join(home, "sessions")
	for _, sid := range []string{"s-keep", "s-old", "s-running"} {
		if err := db.Create(sid, "/tmp/proj", "compose", map[string]any{}); err != nil {
			t.Fatalf("建会话 %s 失败：%v", sid, err)
		}
		if err := os.MkdirAll(filepath.Join(sessionsDir, sid), 0o755); err != nil {
			t.Fatalf("建会话目录 %s 失败：%v", sid, err)
		}
	}
	if err := db.SetState("s-old", "SUCCESS", nil); err != nil {
		t.Fatalf("推进状态失败：%v", err)
	}
	if err := db.SetState("s-running", "EXECUTE", nil); err != nil {
		t.Fatalf("推进状态失败：%v", err)
	}
	// 把两条老会话的 created_at 拨回 2020 年（其余列不动）
	for _, sid := range []string{"s-old", "s-running"} {
		if err := db.ExecRaw("UPDATE sessions SET created_at='2020-01-01T00:00:00+00:00'" +
			" WHERE id='" + sid + "'"); err != nil {
			t.Fatalf("改时间失败：%v", err)
		}
	}

	now, _ := store.ParseISO("2026-09-19T00:00:00+00:00")
	removed := gc.PruneSessions(db, sessionsDir, 1, 14, now)
	if len(removed) != 1 || removed[0] != "s-old" {
		t.Fatalf("应只回收超期终态的 s-old，实际：%v", removed)
	}
	rows, err := db.List(1000)
	if err != nil {
		t.Fatalf("列会话失败：%v", err)
	}
	ids := map[string]bool{}
	for _, row := range rows {
		id, _ := row.Get("id")
		text, _ := id.(string)
		ids[text] = true
	}
	if ids["s-old"] {
		t.Errorf("s-old 的 DB 行应已删除")
	}
	if !ids["s-keep"] || !ids["s-running"] {
		t.Errorf("保留的会话被误删：%v", ids)
	}
	if _, err := os.Stat(filepath.Join(sessionsDir, "s-old")); !os.IsNotExist(err) {
		t.Errorf("s-old 的目录应已删除")
	}
	if _, err := os.Stat(filepath.Join(sessionsDir, "s-running")); err != nil {
		t.Errorf("运行中的会话目录不该动：%v", err)
	}
}

// 孤儿目录（DB 无行）：崩溃中断/手动删库留下的磁盘泄漏要能清掉，别人的目录不动。
//
// `minAgeDays=0` = **不设年龄闸门**（冻结金标口径）；闸门本身见下一条。
func TestPruneOrphanDirsKeepsKnown(t *testing.T) {
	sessionsDir := filepath.Join(t.TempDir(), "sessions")
	for _, name := range []string{"known-1", "known-2", "orphan"} {
		if err := os.MkdirAll(filepath.Join(sessionsDir, name), 0o755); err != nil {
			t.Fatalf("建目录失败：%v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(sessionsDir, "notes.txt"), nil, 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	removed := gc.PruneOrphanDirs(sessionsDir, map[string]bool{"known-1": true, "known-2": true},
		0, time.Now().UTC())
	if len(removed) != 1 || removed[0] != "orphan" {
		t.Fatalf("应只删孤儿目录，实际：%v", removed)
	}
	for _, name := range []string{"known-1", "known-2"} {
		if _, err := os.Stat(filepath.Join(sessionsDir, name)); err != nil {
			t.Errorf("%s 不该被删：%v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(sessionsDir, "notes.txt")); err != nil {
		t.Errorf("非目录条目不该被删：%v", err)
	}
	if got := gc.PruneOrphanDirs(filepath.Join(sessionsDir, "nope"), nil, 0, time.Now().UTC()); len(got) != 0 {
		t.Errorf("目录不存在应为空：%v", got)
	}
}

// v0.56.101 年龄闸门（在册候选②）：`knownIDs` 只是**一次快照** —— 行还在写（失败不阻断会话）、
// 库被换/回滚、刚删掉一行，都会让**有证据的**目录看起来是孤儿，而 `RemoveAll` 不可逆。
//
// 三条都要成立：① 年轻目录留着；② 整棵树都老了的才回收；
// ③ **目录自身旧、后代还在写** 也要留着（只看目录 mtime 的实现会在这里误杀）。
func TestPruneOrphanDirsAgeGate(t *testing.T) {
	sessionsDir := filepath.Join(t.TempDir(), "sessions")
	fresh := filepath.Join(sessionsDir, "s-fresh")
	stale := filepath.Join(sessionsDir, "s-stale")
	nested := filepath.Join(sessionsDir, "s-nested")
	for _, dir := range []string{fresh, stale, nested} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("建目录失败：%v", err)
		}
	}
	for _, dir := range []string{fresh, nested} {
		if err := os.WriteFile(filepath.Join(dir, "transcript.jsonl"), []byte("{}\n"), 0o644); err != nil {
			t.Fatalf("写证据失败：%v", err)
		}
	}
	old := time.Now().UTC().AddDate(0, 0, -30)
	// `s-nested`：**先写文件再把目录自身的时间推旧** —— 于是"目录旧、后代新"，正是只看目录
	// mtime 会误杀的形状（往 `logs/` 追加日志同理：不改父目录 mtime）。
	for _, dir := range []string{stale, nested} {
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatalf("推旧目录时间失败：%v", err)
		}
	}

	removed := gc.PruneOrphanDirs(sessionsDir, map[string]bool{}, gc.OrphanMinAgeDays, time.Now().UTC())
	if len(removed) != 1 || removed[0] != "s-stale" {
		t.Fatalf("只该回收整棵树都过期的那个目录，实际：%v", removed)
	}
	for _, name := range []string{"s-fresh", "s-nested"} {
		if _, err := os.Stat(filepath.Join(sessionsDir, name, "transcript.jsonl")); err != nil {
			t.Errorf("%s 里的证据不该被删：%v", name, err)
		}
	}
	// 同一个目录树，闸门关掉（`minAgeDays=0`）⇒ 剩下两个立刻被回收（冻结口径没被改掉）。
	removed = gc.PruneOrphanDirs(sessionsDir, map[string]bool{}, 0, time.Now().UTC())
	if len(removed) != 2 {
		t.Fatalf("不设闸门时剩下的两个孤儿都该回收，实际：%v", removed)
	}
}

// `PruneSessions` 的 keep 短路：行数 ≤ keep 时**连超期也不动**（用户最近在看的东西）。
func TestPruneSessionsKeepsRecentRowsEvenWhenStale(t *testing.T) {
	fake := &fakeStore{rows: []*pyjson.Object{rowOf(
		"id", "only", "state", "SUCCESS", "created_at", "2020-01-01T00:00:00+00:00")}}
	now, _ := store.ParseISO("2026-09-19T00:00:00+00:00")
	if got := gc.PruneSessions(fake, t.TempDir(), 20, 14, now); len(got) != 0 {
		t.Fatalf("行数 ≤ keep 时不该回收，实际：%v", got)
	}
	if got := gc.PruneSessions(fake, t.TempDir(), 0, 14, now); len(got) != 1 {
		t.Fatalf("keep=0 且超期终态 → 应回收，实际：%v", got)
	}
}

// `collect_stale_bg_pids` 只认终态且不在活动集里的会话（正在跑的不许动）。
func TestCollectStaleBGPIDsSkipsLiveSessions(t *testing.T) {
	sessionsDir := t.TempDir()
	fake := &fakeStore{rows: []*pyjson.Object{
		rowOf("id", "s-done", "state", "ERROR", "created_at", "2026-09-18T00:00:00+00:00"),
		rowOf("id", "s-live", "state", "EXECUTE", "created_at", "2026-09-18T00:00:00+00:00"),
		rowOf("id", "s-active", "state", "SUCCESS", "created_at", "2026-09-18T00:00:00+00:00"),
	}}
	for _, sid := range []string{"s-done", "s-live", "s-active"} {
		if err := os.MkdirAll(filepath.Join(sessionsDir, sid), 0o755); err != nil {
			t.Fatalf("建会话目录 %s 失败：%v", sid, err)
		}
		gc.WriteBGPIDs(filepath.Join(sessionsDir, sid), []int{4321})
	}
	found := gc.CollectStaleBGPIDs(sessionsDir, fake, map[string]bool{"s-active": true})
	if len(found) != 1 || len(found["s-done"]) != 1 {
		t.Fatalf("只应收终态且未活动的 s-done，实际：%v", found)
	}
}

// rowOf 按 `key, value, key, value…` 造一行（键序就是参数序，与金标一致）。
func rowOf(pairs ...string) *pyjson.Object {
	fields := make([]pyjson.Field, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		fields = append(fields, pyjson.F(pairs[i], pairs[i+1]))
	}
	return pyjson.NewObjectFrom(fields...)
}
