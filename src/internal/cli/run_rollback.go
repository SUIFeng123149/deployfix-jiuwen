package cli

import (
	"deployfix/src/internal/rollback"
)

// ── `rollback`（第十二批 · S 轨）───────────────────────────────────────────────
//
// 判据层**整份都在**，而且不止一处：
//   - `internal/agent.PerformRollback`（`core/rollback.py` 71 行的对位：文件恢复 +
//     按部署方式的 compose down / 后台进程残留提示 / systemd·k8s·helm 指引）；
//   - `internal/agent.RollbackSystem`（那一层的 7 条注入点生产装配）；
//   - `internal/sandbox.SnapshotManager`（`rollback_files()`，真文件恢复 + 真写备份）。
//
// **装配在 `internal/rollback`**（2026-10-23 R1 抽出来的那份唯一实现）：以前这段适配器
// 长在本文件里；界面也要回滚入口之后，照抄第二份会让 7 条注入点里任何一处接错的后果
// 变成"回滚跑过了、文件没回来"—— 那种假结论只该有一个可能出错的地方。
// 跨层签名缺口（`RollbackFiles()` 没有 error）的处置也一并搬了过去，见那个包的注释。

// commandRollback `cli/main.py::rollback`（990–1009）：
// 按会话快照回滚：恢复被修改的文件 → 按部署方式下线/提示。
func commandRollback(deps Deps, values map[string][]string) int {
	sessionID := firstValue(values, "session_id")
	record, err := deps.SessionGet(sessionID)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if record == nil {
		writeConsole(deps, "会话不存在: "+sessionID+"\n")
		return ExitBusiness
	}
	lines, err := deps.RollbackRun(deps.SessionDir(sessionID),
		reportString(record, "project_root"), reportString(record, "deploy_method"))
	if err != nil {
		// 两条来源：`agent.GatesClosedError`（闸门关着 ⇒ 这一步**没做**，文案里点名环境变量）
		// 与快照/子进程的真错误。两条都**非 0**（参考实现里 `perform_rollback` 抛出来）。
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	// 参考实现按行首/关键词上色（`rich` 的样式在非 tty 下会被剥掉，所以契约是**文本**，
	// 本层一个 ANSI 序列都不发）。三档的**判定**照抄，只是不上色。
	for _, line := range lines {
		writeConsole(deps, line+"\n")
	}
	return ExitOK
}

// systemRollback 装配 `rollback` 的钩子（判据层：`internal/agent` + `internal/sandbox`，
// 装配在 `internal/rollback`）。
//
// `agent.RollbackSystem` 的 `RunSubprocess` 是**回滚自己的** compose down 原语（挂
// `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）；`sandbox.SnapshotSystem` 的 `Run` 是快照的
// git 事实原语（同一道闸门）—— 两处**同一道**，用户开一次就都开。
func systemRollback(deps *Deps, ctx systemFacts) {
	deps.RollbackRun = func(sessionDir string, projectRoot string,
		deployMethod string) ([]string, error) {
		return rollback.Perform(rollback.Options{
			Config:  ctx.loadConfig,
			Environ: ctx.Environ,
		}, sessionDir, projectRoot, deployMethod)
	}
}
