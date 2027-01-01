package cli

import (
	"deployfix/src/internal/rollback"
)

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
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	for _, line := range lines {
		writeConsole(deps, line+"\n")
	}
	return ExitOK
}

func systemRollback(deps *Deps, ctx systemFacts) {
	deps.RollbackRun = func(sessionDir string, projectRoot string,
		deployMethod string) ([]string, error) {
		return rollback.Perform(rollback.Options{
			Config:  ctx.loadConfig,
			Environ: ctx.Environ,
		}, sessionDir, projectRoot, deployMethod)
	}
}
