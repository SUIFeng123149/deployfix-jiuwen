package cli

import (
	"deployfix/src/internal/agentstdio"
)

func commandWeb(deps Deps, values map[string][]string) int {
	port := intValue(values, "port", 8988)
	host := firstValue(values, "host")
	if host == "" {
		host = "127.0.0.1"
	}
	writeConsole(deps, "✓ 妙手 Web 控制台: http://127.0.0.1:"+pyStr(int64(port))+"\n"+
		"浏览器打开后：输入项目路径 → 开始诊断；审批在页面上点。\n")
	if err := deps.EngineServe(host, port); err != nil {
		writeConsole(deps, "引擎前台运行失败："+err.Error()+"\n")
		return ExitBusiness
	}
	return ExitOK
}

func commandAgent(deps Deps, values map[string][]string) int {
	if !flagValue(values, "stdio") {
		writeConsole(deps, "当前只支持 --stdio（常驻监听端口在 P2）\n")
		return ExitBusiness
	}
	config, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	return deps.AgentStdio(config)
}

func systemAgent(deps *Deps, ctx systemFacts) {
	deps.AgentStdio = func(config map[string]any) int {
		agentDeps := agentstdio.System(agentstdio.SystemOptions{
			Version:    ctx.Version,
			Stdout:     ctx.Stdout,
			Stderr:     ctx.Stderr,
			GateEnv:    ctx.Environ,
			Home:       ctx.Home,
			ConfigPath: ctx.ConfigFile,
			Config:     config,
		})
		return agentstdio.New(agentDeps).Run()
	}
}
