package cli

import (
	"errors"
	"strings"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/diag"
	"deployfix/src/internal/engine"
	"deployfix/src/internal/nativewindow"
	"deployfix/src/internal/release"
	"deployfix/src/internal/setupwizard"
)

// ── `client`（第十二批 · S2 轨）───────────────────────────────────────────────
//
// `cli/main.py::client`（1557–1599）：**客户端壳**（ADR-8 选型 A：原生窗 → 系统浏览器 →
// 打印地址三档降级链）。判据层整份在 `internal/clientshell`（`client/` 的 2093 行对位），
// 本层只做四件事：
//
//	① 读配置 —— **失败不阻断**（参考实现那句「配置有问题（仍会尝试启动）」就是为它写的），
//	   折成空表继续；
//	② `--setup` 先跑开箱向导（判据层 `internal/setupwizard`，命令体与 `setup` 命令**同一份**）；
//	③ 壳本体（`Shell.Run`：起引擎 → 能力表提示 → 可选查更新 → 开界面）；
//	④ 三档地址文案 —— `--url-only` 那一档**地址单独一行、不带任何后缀**（给 `$(...)` 抓）。
//
// 参考实现那一行 `console.print(session.base_url, soft_wrap=True)` 是**不折行**的
// （与 `writeConsole` 的 fold 口径不同档）⇒ 这里走 `writeText`。
func commandClient(deps Deps, values map[string][]string) int {
	urlOnly := flagValue(values, "url_only")
	noWindow := flagValue(values, "no_window")
	tray := flagValue(values, "tray")
	stopOnExit := flagValue(values, "stop_on_exit")
	closeActionFlag := firstValue(values, "close_action")
	setupFirst := flagValue(values, "setup_first")
	checkUpdate := flagValue(values, "check_update")

	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, "配置有问题（仍会尝试启动）："+err.Error()+"\n")
		appConfig = map[string]any{}
	}
	say := func(message string) { writeConsole(deps, message+"\n") }

	// ── 单实例（用户第 3 条的配套账，`handoff/GUI-PLAN.md` 早就登记过）──────────────
	//
	// 为什么必须有：`close_action = tray`（默认）落地之后，客户端**关窗也继续活着**
	// （窗口藏起来、引擎还在跑）。这时用户再双击一次图标，按老形状就是**第二个客户端**
	// ——多一个窗口 + 多一个托盘图标（引擎是幂等的，所以看起来只是"有点乱"，最难查）。
	//
	// 三条口径：
	//
	//	① 名字按**数据目录**派生 ⇒ 临时 `DEPLOYFIX_HOME`（探针 / 双开自测）天然互不干扰；
	//	② 只有"会开界面"的那一档参与（`--url-only` / `--no-window` 是脚本与无人值守用的，
	//	   它们本来就没有窗口可叫回来，拦下来只会让脚本莫名失败）；`deps.Home` 空
	//	   （装配没给数据目录）⇒ 也不参与；
	//	③ 判定拿不到 / 名字建不出来 ⇒ **当作第一个**（宁可多开一个窗口，也绝不让用户
	//	   "双击没反应"）—— 这条口径在 `internal/nativewindow` 里。
	if deps.Home != "" && !urlOnly && !noWindow {
		instance := nativewindow.AcquireInstance(
			nativewindow.InstanceNameFor(deps.Home), nativewindow.DataPathFor(deps.Home))
		defer instance.Release() // 进程活多久，这个名字就占多久
		if !instance.IsFirst() {
			writeConsole(deps, "妙手客户端已经在运行：把它的窗口叫到前面来（同一个数据目录只起一个）\n")
			if instance.ActivateExisting("") {
				writeConsole(deps, "✓ 已把已有窗口叫到前面\n")
			} else {
				writeConsole(deps, "（没找到它的窗口：它可能收在托盘里、或窗口还没建好"+
					"—— 从托盘图标里点「打开界面」）\n")
			}
			return ExitOK
		}
	}

	if setupFirst {
		// `run_setup(app_cfg, interactive=True, say=…)`：`with_selfcheck` 用参考实现的
		// 默认值（`setup_wizard.run_setup` 的签名就是 `with_selfcheck: bool = True`）。
		result, setupErr := deps.SetupRun(setupwizard.RunSetupOptions{
			Config:        appConfig,
			Interactive:   true,
			WithSelfcheck: true,
			Say:           say,
		})
		if setupErr != nil {
			// 参考实现不捕 —— `run_setup` 抛出去就是退出码 1（这里同样响亮，不静默降级）。
			writeConsole(deps, setupErr.Error()+"\n")
			return ExitBusiness
		}
		if result != nil && result.Blocked() {
			writeConsole(deps, "向导里有阻断项：界面仍会打开，可在里面继续处理\n")
		}
	}

	session, err := deps.ClientShellRun(
		clientshell.ShellOptions{
			Config: appConfig, ConfigGiven: true, Say: say,
			// 关窗那一刻**再读一次** `[client] close_action`（用户改完设置不必重启客户端）。
			CloseActionReader: clientCloseActionReader(deps, closeActionFlag),
			// v0.56.136：托盘「打开界面」用得上 —— 引擎每次 start 都重发 token，页面上留的是旧的
			// （引擎重启后整页 401，真机表现就是「设置页全都保存不上」）。
			TokenReader: func() string { return engine.TokenOnDisk(deps.Home) },
		},
		clientshell.RunOptions{
			// `window=not (no_window or url_only)`：`--url-only` 天然不开窗。
			Window: !(noWindow || urlOnly),
			Tray:   tray,
			Block:  true,
			// v0.56.64（用户第 4 条）：`--stop-on-exit` **不再**走那条"在用户关窗之前就把
			// 引擎杀掉"的老路（`StopOnExit` 挂在 `Shell.Run` 的 defer 上，而窗口档非阻塞返回）。
			// 生产改传 `StopEngineAfterWindow`：关窗 → 画"正在关闭引擎…" → 停引擎 → 等它真死
			// → 退出（`Shell.AwaitWindowClose`）。`StopOnExit` 保持 false，老形状（金标
			// `cl_run_stop_on_exit`）一个字没动。
			StopOnExit:            false,
			StopEngineAfterWindow: stopOnExit,
			// v0.56.65（用户第 3 条）：关窗动作的**初始值**（`--close-action` > `[client] close_action`
			// > 默认 `tray`）；真正的裁决在关窗那一刻由 `CloseActionReader` 给。
			CloseAction: clientCloseActionInitial(appConfig, closeActionFlag),
			URLOnly:     urlOnly,
			CheckUpdate: checkUpdate,
		})
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if session == nil {
		writeConsole(deps, "客户端壳没有回结果（`Shell.Run` 返回 nil）\n")
		return ExitBusiness
	}

	if urlOnly {
		// `--url-only` 是给脚本 / 无人值守用的：**地址单独一行、不带任何后缀** ——
		// 否则 `http://127.0.0.1:8988（窗口后端：none）` 这种连写会让 `$(...)` 抓下来就用不了
		// （v0.32.0 实测：验收脚本按空格切词时把中文括号也带上了）。
		writeText(deps.Stdout, session.BaseURL+"\n")
		writeConsole(deps, "窗口后端："+session.Window+"\n")
	} else {
		writeConsole(deps, "✓ 界面地址 "+session.BaseURL+"（窗口后端："+session.Window+"）\n")
	}
	if len(session.Hints) > 0 {
		writeConsole(deps, "提示："+strings.Join(session.Hints, "；")+"\n")
	}
	if session.Update != nil {
		writeConsole(deps, "新版本可用："+pyStr(rowGet(session.Update, "available"))+
			"（当前 "+pyStr(rowGet(session.Update, "current"))+"）　"+
			pyStr(rowGet(session.Update, "url"))+"\n")
	}
	return ExitOK
}

// ── 关窗动作（用户第 3 条：最小化到托盘 / 彻底退出）────────────────────────────
//
// 三处的优先级是**一条链**（写在一处，免得三份口径各说各话）：
//
//	`--close-action`（命令行，一次性）> `[client] close_action`（设置页写的）> 默认 `tray`。
//
// 命令行那一格是**隐藏项**（`command_tree.json` 里 `Hidden=true`）：Go 侧的命令树/帮助
// 与参考实现**逐字节对平**（`testdata/golden/cli` 的 `help_client`，Python 侧没有这个开关
// 且已冻结）⇒ 加一个可见开关会当场打红那条金标。隐藏项照旧能被解析、能被文档提到。

// clientCloseActionFlag 把 `--close-action` 折成（动作, 认不认得）；没给 ⇒ 空串 + false。
func clientCloseActionFlag(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", false
	}
	return clientshell.NormalizeCloseAction(raw)
}

// clientCloseActionInitial 是**开跑那一刻**的动作（`RunOptions.CloseAction`）。
func clientCloseActionInitial(config map[string]any, flag string) string {
	if action, _ := clientCloseActionFlag(flag); action != "" {
		return action
	}
	action, _ := clientshell.CloseActionOf(config)
	return action
}

// clientCloseActionReader 交上"关窗那一刻再读一次"的那个函数。
//
// 为什么是函数而不是一个值：用户在**设置页**把动作改完之后，下次关窗就该按新的办
// （重启客户端才生效是最容易被骂的那种"设置不生效"）。命令行显式给了 ⇒ 它锁死。
func clientCloseActionReader(deps Deps, flag string) func() (string, bool) {
	if action, known := clientCloseActionFlag(flag); action != "" {
		return func() (string, bool) { return action, known }
	}
	return func() (string, bool) {
		if deps.LoadConfig == nil {
			return clientshell.CloseActionTray, true
		}
		config, err := deps.LoadConfig()
		if err != nil {
			// 读不到配置**不改变**用户的选择（默认档）—— 但也不静默：壳那边会照实说动作。
			return clientshell.CloseActionTray, true
		}
		return clientshell.CloseActionOf(config)
	}
}

// clientDiagExport 交上托盘菜单「导出诊断包」那一项的生产闭包（第十七批 T4 轨）。
//
// 参考实现 `client._run_tray.on_diag`（`python-reference/src/deployfix/client.py:530-536`）：
//
//	with contextlib.suppress(Exception):
//	    bundle = collect(shell.config); path = write_bundle(bundle, Path.cwd())
//	    say(f"诊断包：{path}（{summary(bundle)}）")
//
// 落点 `Path.cwd()` = **进程当下工作目录** ⇒ 这里用 `ctx.BaseDir`（入口给的 `os.getcwd()`；
// 本层不许 import `os`，见 `assembly_test.go` 的 `TestLayerOwnsNoPrimitive`）。
//
// 四条口径：
//   - **用壳正在用的那一份配置**（`Shell.exportDiag` 把 `s.config` 递进来），不重新读盘 ——
//     界面里看到的就是包里带走的；
//   - 两个钩子（`DiagCollect` / `DiagWrite`）直接复用 `systemDiag` 已装配的那一对
//     （`system_wire.go` 里 `systemDiag` 排在 `systemClient` 前面 ⇒ 到这里必然非 nil）；
//   - `ctx.BaseDir` 空 ⇒ 回 `"."`（与 `run_diagnose.go` 的文件头同口径：空 = 不接基目录，
//     相对路径原样交给 OS）；
//   - 出错**响亮**（例外：参考实现用 `contextlib.suppress` 在这里静默吞，见 `Shell.exportDiag`）。
func clientDiagExport(deps Deps, ctx systemFacts) func(config map[string]any) (string, string, error) {
	return func(config map[string]any) (string, string, error) {
		if deps.DiagCollect == nil || deps.DiagWrite == nil {
			return "", "", errors.New("诊断包这一档没接线（`diag` 的钩子是空的）")
		}
		bundle := deps.DiagCollect(diag.CollectOptions{Config: config})
		outDir := ctx.BaseDir
		if strings.TrimSpace(outDir) == "" {
			outDir = "."
		}
		path, err := deps.DiagWrite(bundle, outDir)
		if err != nil {
			return "", "", err
		}
		return path, diag.Summary(bundle), nil
	}
}

// ── 生产装配（判据层：`internal/clientshell` + `internal/engine` / `internal/capabilities` /
//    `internal/release` / `internal/config`）────────────────────────────────────

// engineInfoAdapter 把 `*engine.Info` 接到 `clientshell.EngineInfo` 上。
//
// 为什么需要适配：`clientshell.EngineInfo` 要的是 `BaseURL()` / `Token()` **两个方法**，
// 而 `engine.Info` 的 token 是**字段**（`Token string`；`engine.json` 不含它，
// 它单独存在 0600 的 token 文件里）。这是**数据适配**，不是第二实现。
type engineInfoAdapter struct{ info *engine.Info }

func (a engineInfoAdapter) BaseURL() string { return a.info.BaseURL() }
func (a engineInfoAdapter) Token() string   { return a.info.Token }

// systemClient 装配 `client` 的那一条钩子（判据层 `internal/clientshell`）。
//
// 五个"上层钩子"**必须由 CLI 传**（`clientshell/system.go` 的注释点名了这一点；
// 不传的话 `System()` 会装一个"响亮回未迁移"的替身 —— 那是给别的调用方留的形状，
// CLI 这条路上五个都得是真实现）：
//
//	EngineStart / EngineStop `cli` 已有的引擎钩子（**同一个** `internal/engine` 装配：
//	                        `AppDir` / `CreateApp` 都在 `System()` 里绑好，不另起一份）；
//	Capabilities            `capabilities.Build`（`ObjectAsMap` 转成客户端壳要的 map）；
//	UpdateCheck             `release.CheckUpdate`（闸门在那一层，查不到就算 —— 壳自己吞）；
//	ConfigLoader            `cli` 已有的 `LoadConfig`（同一份配置文件，不许分叉）。
func systemClient(depsOut *Deps, ctx systemFacts) {
	capsDeps := capabilities.System(capabilities.SystemOptions{
		Version: ctx.Version, Home: ctx.Home, GateEnv: ctx.Environ,
	})
	releaseDeps := release.System(release.SystemOptions{GateEnv: ctx.Environ})

	shellDeps := clientshell.System(clientshell.SystemOptions{
		GateEnv: ctx.Environ,
		EngineStart: func(config map[string]any) (clientshell.EngineInfo, error) {
			// `engine.start(config)`：host / port **留零值**让 `internal/engine` 用它自己
			// 的默认档（与 `engine start` 命令体的 `127.0.0.1` / `0` 是同一份默认）。
			info, err := depsOut.EngineStart(config, "", 0, engine.DefaultWaitS)
			if err != nil {
				writeConsole(*depsOut, "引擎自动启动失败："+err.Error()+"\n")
				// 自动端口被 Windows 排除段覆盖时，换到段外重试一次。显式
				// [engine] port 和命令行 engine start 不走这条客户端兜底。
				if !clientEngineAutoPortAllowed(config) {
					return nil, err
				}
				if engine.GateClosedNetwork(ctx.Environ) {
					return nil, err
				}
				if candidate, retryErr := clientStartOutsideExclusions(ctx, config,
					clientEngineRetryStart(ctx, depsOut)); retryErr == nil {
					info, err = candidate, nil
				} else {
					writeConsole(*depsOut, "引擎自动端口回退失败："+retryErr.Error()+"\n")
				}
			}
			if err != nil {
				return nil, err
			}
			if info == nil {
				return nil, errNoEngineInfo
			}
			return engineInfoAdapter{info: info}, nil
		},
		EngineStop: func(config map[string]any) (bool, error) {
			return depsOut.EngineStop(config, engine.DefaultStopTimeoutS)
		},
		Capabilities: func(config map[string]any) (map[string]any, error) {
			caps := capabilities.Build(capsDeps, capabilities.BuildOptions{Config: config})
			return capabilities.ObjectAsMap(caps), nil
		},
		UpdateCheck: func(config map[string]any) (any, error) {
			return release.CheckUpdate(releaseDeps, objectOfMap(config),
				release.DefaultCheckOptions())
		},
		ConfigLoader: depsOut.LoadConfig,
	})

	depsOut.ClientShellRun = func(shell clientshell.ShellOptions,
		run clientshell.RunOptions) (*clientshell.Session, error) {
		// 第十五批 · 客户端轨：**窗口档**（第 ① 档 = Edge 应用模式窗口，D45）在这里装上 ——
		// 不装的话 `Shell.Run(window=True)` 会因为"Go 侧没有 webview 绑定"退回
		// `run(window=False)`，用户看到的是"命令跑完了、界面没开"（见 `system_client_window.go`）。
		// 调用方自己给了 `WindowOpener`（单测 / 定制壳）就一个字都不动。
		shell = clientShellOptions(shell, ctx, shellDeps.Browser)
		// 托盘菜单「导出诊断包」的生产闭包（第十七批 T4 轨）：装在**装配层**而不是命令体，
		// 因为 `diag` 那两个钩子（`DiagCollect` / `DiagWrite`）是 `systemDiag` 装配的，
		// 到 `systemClient` 时已经非 nil（`system_wire.go` 的顺序：Diag 在前，Client 在后）。
		// 调用方自己给了就不动（与上面几条四条 `if` 同一口径）。
		if shell.DiagExport == nil {
			shell.DiagExport = clientDiagExport(*depsOut, ctx)
		}
		instance := clientshell.NewShell(shellDeps, shell)
		session, err := instance.Run(run)
		// 第 ⓪ 档（内嵌 WebView2 原生窗口）**是我们进程的窗口**：主协程一退进程就结束、
		// 窗口跟着没了。所以这里必须把它留住 —— 关窗（消息循环结束）之后才返回。
		// Edge 档不存在这一步（那时窗口是浏览器进程的，我们退出不影响它）。
		//
		// v0.56.64（用户第 4 条）：**这一段同时是"关窗 → 停引擎 → 等它真死 → 退出"的唯一落点**
		// （`AwaitWindowClose`）；窗口为空（①/② 档）时它也照做，只是没有关闭动画。
		instance.AwaitWindowClose(session, instance.NativeWindow(), clientshell.CloseOptions{
			StopEngine: run.StopEngineAfterWindow,
		})
		return session, err
	}
}

func clientStartOutsideExclusions(ctx systemFacts, config map[string]any,
	start func(map[string]any, string, int, float64) (*engine.Info, error),
) (*engine.Info, error) {
	text, err := engine.ReadPortExclusions()
	if err == nil {
		port, ok := engine.SuggestPortWithExclusions(text)
		if ok {
			return start(config, "127.0.0.1", port, engine.DefaultWaitS)
		}
	}
	ranges := engine.ParseExcludedRanges(text)
	port, ok := engine.FreePortOutsideExclusions(func() ([]engine.PortRange, error) {
		return ranges, nil
	})
	if !ok {
		return nil, errNoClientAutoPort
	}
	return start(config, "127.0.0.1", port, engine.DefaultWaitS)
}

func clientStartWithPorts(config map[string]any,
	start func(map[string]any, string, int, float64) (*engine.Info, error),
	portRanges func() ([]engine.PortRange, error),
	freePort func(func() ([]engine.PortRange, error)) (int, bool),
) (*engine.Info, error) {
	ranges, err := portRanges()
	if err != nil {
		return nil, err
	}
	port, ok := freePort(func() ([]engine.PortRange, error) { return ranges, nil })
	if !ok {
		return nil, errNoClientAutoPort
	}
	return start(config, "127.0.0.1", port, engine.DefaultWaitS)
}

func clientEngineRetryStart(_ systemFacts, deps *Deps) func(map[string]any, string, int, float64) (*engine.Info, error) {
	return deps.EngineStart
}

var errNoClientAutoPort = errors.New("默认端口段不可用，且找不到段外空闲端口")

// clientEngineAutoPortAllowed 只接管客户端自动选端口；用户显式写的端口保持原样。
func clientEngineAutoPortAllowed(config map[string]any) bool {
	raw, present := config["engine"]
	if !present {
		return true
	}
	engineCfg, ok := raw.(map[string]any)
	if !ok {
		return true
	}
	port, present := engineCfg["port"]
	if !present || port == nil || port == "" {
		return true
	}
	return false
}

// errNoEngineInfo 是"引擎启动没报错但也没给连接信息"那一档（**响亮**，不静默折成空 URL）。
var errNoEngineInfo = engineStartEmptyError{}

type engineStartEmptyError struct{}

func (engineStartEmptyError) Error() string {
	return "引擎启动没有报错，却没有回连接信息（`internal/engine.Start` 回了 nil）" +
		"—— 客户端壳拿不到界地址，这一步**没做成**"
}
