package cli

import (
	"deployfix/src/internal/agentstdio"
)

// ── `web` / `agent`（`cli/main.py` 1349–1361 与 2248–2258）─────────────────────
//
// 两条都"前台阻塞"（`web` 起 HTTP 服务、`agent --stdio` 起 NDJSON 协议循环），
// 所以它们的形状与 `engine serve` 同一档：**命令体只有几行，退出码由被调层给**。
//
// `web` 的判据层就是 `engine serve` 那一份（参考实现两条都走 `create_app()`，
// 而 Go 侧 `Deps.EngineServe` 的生产实现 = `internal/engine.Serve` → `web.Build(...).Handler()`）
// ⇒ **不新增注入点**：`web` 复用 `EngineServe`（同一份装配、同一个 handler）。
func commandWeb(deps Deps, values map[string][]string) int {
	port := intValue(values, "port", 8988)
	host := firstValue(values, "host")
	if host == "" {
		host = "127.0.0.1"
	}
	// 参考实现把地址里的 host **写死成 127.0.0.1**（`--host` 只影响绑定），照抄。
	writeConsole(deps, "✓ 妙手 Web 控制台: http://127.0.0.1:"+pyStr(int64(port))+"\n"+
		"浏览器打开后：输入项目路径 → 开始诊断；审批在页面上点。\n")
	if err := deps.EngineServe(host, port); err != nil {
		writeConsole(deps, "引擎前台运行失败："+err.Error()+"\n")
		return ExitBusiness
	}
	return ExitOK
}

// commandAgent `cli/main.py::agent`（2248–2258）。
//
//	没有 `--stdio` → 黄字"当前只支持 --stdio（常驻监听端口在 P2）" + **退出码 1**
//	有 `--stdio`   → `raise typer.Exit(code=run_stdio_agent(config=load_config()))`
//	                 （退出码**就是**那一层的返回值，本层不翻译、不加话）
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

// systemAgent 装配 `agent --stdio` 的钩子（判据层 `internal/agentstdio`）。
//
// `--stdio` 的输出是**协议通道**（NDJSON）：三条流必须原样转过去，本层不夹任何"给人看的话"
// （与 `pick-folder` 的 JSON 通道同一条纪律）。`Config` 用命令体已经读好的那一份
// （参考实现就是 `run_stdio_agent(config=load_config())`）。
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
