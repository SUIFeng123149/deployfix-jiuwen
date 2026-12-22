package cli

// ── 第十一批 · H 轨：26 条命令的接线入口（**一处调用**）─────────────────────────
//
// 每个 `system<组>` 只往 `Deps` 上填**自己那一组**字段（它们的判据层各自是一个已迁完的包），
// 谁都不读机器 —— 机器事实一律经 `systemFacts` 由 `SystemOptions` 进来（见 `system.go`）。
//
// 为什么拆成"每组一个函数、每组一个文件"：这一批一次接了 26 条命令、45 个新钩子；
// 全塞进 `System()` 会让那个函数变成三百行、而且"哪条命令接了什么"再也读不出来。
// `Deps.Require()` 在最后统一点名 ⇒ **漏接一个当场 panic**，不会静默降级。
func systemWire(deps *Deps, ctx systemFacts) {
	systemConfig(deps, ctx)
	systemCheck(deps, ctx)
	systemEval(deps, ctx)
	systemGC(deps, ctx)
	systemDiag(deps, ctx)
	systemSelfcheck(deps, ctx)
	systemDeps(deps, ctx)
	systemTools(deps, ctx)
	systemKB(deps, ctx)
	systemAgent(deps, ctx)
	systemService(deps, ctx)
	systemRemote(deps, ctx)
	// 第十二批 · S 轨：`report` / `replay` / `rollback`
	systemReport(deps, ctx)
	systemRollback(deps, ctx)
	// 第十二批 · S2 轨：会话三条（`diagnose` / `up` / `resume`）+ C 组四条
	systemSession(deps, ctx)
	systemClient(deps, ctx)
	systemClientInstall(deps, ctx)
	systemUpdate(deps, ctx)
	// 第十三批 · S3 轨：`ask`（两块交互原语 + `internal/intake` 的七缝判据面）
	systemAsk(deps, ctx)
	// M6 · N5：确定性执行档（`[deploy].executor = "direct"` 时 `up` 走它；默认路径不碰）
	systemDirect(deps, ctx)
}
