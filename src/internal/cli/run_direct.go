package cli

import (
	"deployfix/src/internal/directexec"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

func directExecution(appConfig map[string]any, mission string,
	getenv func(string) string) (bool, string, error) {
	if mission != "bringup" {
		return false, "", nil
	}
	return directexec.UseDirect(appConfig, getenv)
}

type DirectRunOptions struct {
	Profile *models.ProjectProfile
	// Port 用户 `--port` 给的端口（0 = 没给）。
	Port int
	Yes  bool
	// Config 本次的整份配置（intake 装配与验证都要它）。
	Config map[string]any
	// Source 执行器来源（`config.DeployExecutor` 给的那一句；打给用户看，不是契约）。
	Source string
}

func runDirectExecution(deps Deps, cfg DirectRunOptions) int {
	if deps.DirectRun == nil {
		writeConsole(deps, "确定性执行档（executor=direct）没装配好：缺 DirectRun 钩子。"+
			"请把 [deploy].executor 改回 agent（默认），或重新安装产品\n")
		return ExitBusiness
	}
	return deps.DirectRun(cfg)
}

func selfcheckSkipLLM(useDirect bool) bool { return useDirect }

func deployPort(options *pyjson.Object) int {
	if value, present := objectGet(options, "port"); present && value != nil {
		return intNumber(value)
	}
	return 0
}
