package cli

import (
	"strconv"
	"strings"

	"deployfix/src/internal/engine"
)

// ── `engine *` 的四条命令体（`cli/main.py` 2190–2246）───────────────────────────
//
// 这四条（`start` / `stop` / `status` / `serve`）是**跨进程契约**：客户端壳、远程编排与
// 验收脚本都读 `~/.deployfix/engine/engine.json`。判据层是 `internal/engine`
// （`engine.py` 621 行，P3 第三块），这一层只做装配 + 那几行**用户可见文案**。
//
// **`engine serve` 在本轮（P3 第八块）接上了**：它此前登记"缺 `web/app.py::create_app`
// 的生产装配面"，那一半由 P3 第六块解除（`internal/web.Build(...).Handler()`），
// **最后一块缺口**是"UI 静态文件住在哪" —— 没有它，接上就是"引擎起来了 `/` 却 404"
// （白屏）。现在 `internal/webstatic` 把 `web/static/index.html` 的**逐字节副本**
// 用 `go:embed` 编进二进制，`web.Build` 的 `Handler()` 接管 `/` ⇒ 整条链才真的通。

// commandEngineStart `cli/main.py::engine_start`（2195）。
//
// 参考实现的文案逐字：
//
//	✓ 引擎已就绪 <base_url>（pid <pid>，v<version>）
//	  协议面: <base_url>/api/v1/capabilities
//	  token : <token_path>（请求头 X-DeployFix-Token）
//
// 失败（`RuntimeError`）→ `引擎启动失败：<exc>` + 退出码 1。
func commandEngineStart(deps Deps, values map[string][]string) int {
	config := loadConfigOrEmpty(deps)
	host := firstValue(values, "host")
	if host == "" {
		host = "127.0.0.1"
	}
	port := intValue(values, "port", 0)
	waitS := floatValue(values, "wait_s", engine.DefaultWaitS)
	info, err := deps.EngineStart(config, host, port, waitS)
	if err != nil {
		writeConsole(deps, "引擎启动失败："+err.Error()+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 引擎已就绪 "+info.BaseURL()+"（pid "+strconv.Itoa(info.Pid)+
		"，v"+info.Version+"）\n")
	writeConsole(deps, "  协议面: "+info.BaseURL()+"/api/v1/capabilities\n")
	writeConsole(deps, "  token : "+deps.EngineTokenPath(config)+"（请求头 X-DeployFix-Token）\n")
	return ExitOK
}

// commandEngineStop `cli/main.py::engine_stop`（2215）：幂等（本来就没有实例 → 说明白）。
func commandEngineStop(deps Deps, values map[string][]string) int {
	config := loadConfigOrEmpty(deps)
	timeout := floatValue(values, "timeout", engine.DefaultStopTimeoutS)
	stopped, err := deps.EngineStop(config, timeout)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if stopped {
		writeConsole(deps, "✓ 引擎已停止\n")
		return ExitOK
	}
	writeConsole(deps, "没有在运行的引擎\n")
	return ExitOK
}

// commandEngineStatus `cli/main.py::engine_status`（2224）：未运行 → **退出码 1**
// （脚本与客户端壳按退出码分支）。
//
// ⚠ 参考实现这一行调的是 `token_path()`（**不传 config**）—— 与上一行的
// `status(load_config())` 不是同一个数据目录来源。照抄（这是金标 `engine_status` 之外
// 唯一一处，只有引擎真的在跑时才看得见）。
func commandEngineStatus(deps Deps) int {
	config := loadConfigOrEmpty(deps)
	info, err := deps.EngineStatus(config)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if info == nil {
		writeConsole(deps, "引擎未运行（deployfix engine start 启动）\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 运行中 "+info.BaseURL()+"（pid "+strconv.Itoa(info.Pid)+
		"，启动于 "+info.StartedAt+"）\n")
	writeConsole(deps, "  token: "+deps.EngineTokenPath(nil)+"\n")
	return ExitOK
}

// commandEngineServe `cli/main.py::engine_serve`（2237，**隐藏命令**）：
//
//	@engine_app.command("serve", hidden=True)
//	def engine_serve(host: str = typer.Argument("127.0.0.1"),
//	                 port: int = typer.Argument(8988)) -> None:
//	    from deployfix.engine import serve
//	    serve(host, port)
//
// 前台**阻塞**：正常情况永远不返回（`http.Server.ListenAndServe`），由 `engine start`
// 拉起、`engine stop` 收掉。默认值逐字照抄（`127.0.0.1` / `8988`）——
// 它们是**跨进程契约**（`engine.start` 的 argv 里带着这两个值）。
//
// 一处**有意差异**：参考实现不 catch —— `serve()` 抛出去就是 typer 的 traceback + 退出码 1；
// Go 侧没有 traceback，所以这里写成一行点名的报错 + 退出码 1（同样是"响亮"，不静默降级）。
func commandEngineServe(deps Deps, values map[string][]string) int {
	host := "127.0.0.1"
	if items, ok := values["host"]; ok && len(items) > 0 {
		host = items[len(items)-1]
	}
	port := intValue(values, "port", 8988)
	if err := deps.EngineServe(host, port); err != nil {
		writeConsole(deps, "引擎前台运行失败："+err.Error()+"\n")
		return ExitBusiness
	}
	return ExitOK
}

// commandPickFolder `cli/main.py:1439 pick_folder`（P3 第十三块接线）。
//
// 参考实现只有两行：
//
//	from deployfix import folder_pick as fp
//	raise typer.Exit(code=fp.main([initial]))
//
// 三处照抄：
//   - 参数是**位置参数**（`typer.Argument("")`），缺省空串；
//   - 退出码**就是** `folder_pick.main` 的返回值（2 = 拿不到 GUI、3 = 其它异常、0 = 成功/取消）
//     —— 本层不翻译、不截断（那个契约在金标域 `folderpick` 里冻着）；
//   - 输出走 `deps.Stdout`（**stdout 是 JSON 协议通道**：引擎的「浏览…」按钮按行解析它，
//     所以这里不许夹任何"给人看的话"——与 `agent --stdio` 同一条纪律）。
func commandPickFolder(deps Deps, values map[string][]string) int {
	initial := ""
	if items := values["initial"]; len(items) > 0 {
		initial = items[len(items)-1]
	}
	return deps.PickFolder([]string{initial}, deps.Stdout)
}

// loadConfigOrEmpty `load_config()`：读不到就按"没有用户配置"处理（参考实现的
// `settings.snapshot()` 也把解析失败折成默认值）。
func loadConfigOrEmpty(deps Deps) map[string]any {
	config, err := deps.LoadConfig()
	if err != nil || config == nil {
		return map[string]any{}
	}
	return config
}

// floatValue 读一个选项的浮点值（缺省 → fallback）；解析不了也回落
// （click 会在参数层报错，本层不重复那道判据）。
func floatValue(values map[string][]string, name string, fallback float64) float64 {
	items, ok := values[name]
	if !ok || len(items) == 0 {
		return fallback
	}
	parsed, err := strconv.ParseFloat(strings.TrimSpace(items[len(items)-1]), 64)
	if err != nil {
		return fallback
	}
	return parsed
}
