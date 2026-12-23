package cli

import (
	"strings"
	"time"

	"deployfix/src/internal/gc"
	"deployfix/src/internal/store"
	"deployfix/src/internal/toolchain"
)

// ── `gc`（`cli/main.py::gc`，1296–1345）─────────────────────────────────────
//
// 五件事的**顺序是契约**（用户看到的行序）：
//
//	① `--tools`：删用户级工具链安装（有 → 绿一行 + 目录；没有 → 暗色一行 + 目录）
//	② 回收过期会话（目录 + DB）→ 绿一行（带 id 列表）或暗色一行
//	③ 孤儿会话目录（DB 无行**且整棵树 14 天没动过** —— v0.56.101 年龄闸门）→ **只在有**的时候打一行
//	④ 残留后台进程记录 → 没有就暗色一行并**在这里结束**
//	⑤ `--kill-stale`：逐个会话打一行"已退出/已终止 / 跳过(不可校验)或失败"
//
// 本层的钩子只做"数据与动作"，**路径拼法留在生产闭包**（这一层没有那个 os 包，
// 也不该知道 `sessions.db` / `sessions/` 怎么拼 —— 那是 `internal/store` 与
// `internal/gc` 的既有口径）。
func commandGC(deps Deps, values map[string][]string) int {
	config := loadConfigOrEmpty(deps)
	keep := intValue(values, "keep", 20)
	maxAge := intValue(values, "max_age", 14)

	if flagValue(values, "tools") {
		removed, err := deps.GCToolsRemove()
		if err != nil {
			writeConsole(deps, err.Error()+"\n")
			return ExitBusiness
		}
		if len(removed) > 0 {
			writeConsole(deps, "✓ 已删除用户级工具链: "+strings.Join(removed, ", ")+
				"（"+deps.ToolsDir(config)+"）\n")
		} else {
			writeConsole(deps, "无用户级工具链安装（"+deps.ToolsDir(config)+"）\n")
		}
	}

	removedSessions, err := deps.GCPruneSessions(keep, maxAge)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if len(removedSessions) > 0 {
		writeConsole(deps, "✓ 已回收 "+pyStr(int64(len(removedSessions)))+" 个过期会话: "+
			strings.Join(removedSessions, ", ")+"\n")
	} else {
		writeConsole(deps, "无可回收会话（运行中/未超期/在保留窗口内）\n")
	}

	orphans, err := deps.GCPruneOrphans()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if len(orphans) > 0 {
		writeConsole(deps, "✓ 已清理 "+pyStr(int64(len(orphans)))+" 个孤儿会话目录: "+
			strings.Join(orphans, ", ")+"\n")
	}

	stale, err := deps.GCStalePIDs()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if len(stale) == 0 {
		writeConsole(deps, "无残留后台进程记录\n")
		return ExitOK
	}
	for _, sessionID := range sortedPIDSessions(stale) {
		writeConsole(deps, "残留进程 "+sessionID+": "+pyRepr(intsToPy(stale[sessionID]))+"\n")
	}
	if flagValue(values, "kill_stale") {
		for _, sessionID := range sortedPIDSessions(stale) {
			killed := deps.GCKillPIDs(sessionID, stale[sessionID])
			parts := make([]string, 0, len(stale[sessionID]))
			for _, pid := range stale[sessionID] {
				verdict := "跳过(不可校验)或失败"
				if killed[pid] {
					verdict = "已退出/已终止"
				}
				parts = append(parts, pyStr(int64(pid))+":"+verdict)
			}
			writeConsole(deps, "  "+sessionID+": "+strings.Join(parts, "，")+"\n")
		}
	}
	return ExitOK
}

// sortedPIDSessions 按**键排序**遍历"会话 → 残留 pid"的表。
//
// 参考实现是 Python `dict`（插入序，来自 `store.list(1000)` 的时间倒序）⇒ Go 侧按键排序是
// **唯一确定**的口径；这处顺序差异登记在 docs_section（与裸 `config` 的"按键排序"同源：
// Go 的 map 没有插入序）。
func sortedPIDSessions(table map[string][]int) []string {
	out := make([]string, 0, len(table))
	for key := range table {
		out = append(out, key)
	}
	sortStrings(out)
	return out
}

// intsToPy 把 `[]int` 折成 `[]any`（`pyRepr` 要的是 Python 列表的形状）。
func intsToPy(items []int) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, int64(item))
	}
	return out
}

// systemGC 装配 `gc` 的五条钩子（判据层 `internal/gc` + `internal/store` + `internal/toolchain`）。
//
// `*store.Store` **直接**满足 `gc.SessionLister`（`List(limit) ([]*pyjson.Object, error)` /
// `Delete(id) error` 两个方法逐字对上）—— 所以这里不写适配器（多一层适配就多一处会漂的镜像）。
func systemGC(deps *Deps, ctx systemFacts) {
	sessionsDir := hostJoin(ctx.Home, "sessions")
	dbPath := hostJoin(ctx.Home, "sessions.db")
	openStore := func() (*store.Store, error) { return store.Open(dbPath) }

	deps.GCToolsRemove = func() ([]string, error) {
		toolDeps := toolchain.System(toolchain.SystemOptions{GateEnv: ctx.Environ})
		config := ctx.loadConfig()
		rows, err := toolchain.ListInstalled(toolDeps, config)
		if err != nil {
			return nil, err
		}
		removed := []string{}
		for _, raw := range rows {
			if !truthy(rowGet(raw, "installed")) {
				continue
			}
			key := pyStr(rowGet(raw, "key"))
			if _, err := toolchain.Remove(toolDeps, key, config); err != nil {
				return removed, err
			}
			removed = append(removed, key)
		}
		return removed, nil
	}

	deps.GCPruneSessions = func(keep int, maxAgeDays int) ([]string, error) {
		db, err := openStore()
		if err != nil {
			return nil, err
		}
		defer func() { _ = db.Close() }()
		return gc.PruneSessions(db, sessionsDir, keep, maxAgeDays, time.Now().UTC()), nil
	}

	deps.GCPruneOrphans = func() ([]string, error) {
		db, err := openStore()
		if err != nil {
			return nil, err
		}
		defer func() { _ = db.Close() }()
		known := map[string]bool{}
		rows, err := db.List(1000)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			known[pyStr(rowGet(row, "id"))] = true
		}
		return gc.PruneOrphanDirs(sessionsDir, known, gc.OrphanMinAgeDays, time.Now().UTC()), nil
	}

	deps.GCStalePIDs = func() (map[string][]int, error) {
		db, err := openStore()
		if err != nil {
			return nil, err
		}
		defer func() { _ = db.Close() }()
		return gc.CollectStaleBGPIDs(sessionsDir, db, map[string]bool{}), nil
	}

	deps.GCKillPIDs = func(sessionID string, pids []int) map[int]bool {
		return gc.KillPIDs(gc.System(), pids, hostJoin(sessionsDir, sessionID))
	}
}
