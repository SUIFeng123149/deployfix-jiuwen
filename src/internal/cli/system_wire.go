package cli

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
