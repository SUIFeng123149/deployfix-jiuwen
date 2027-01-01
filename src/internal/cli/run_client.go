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
		result, setupErr := deps.SetupRun(setupwizard.RunSetupOptions{
			Config:        appConfig,
			Interactive:   true,
			WithSelfcheck: true,
			Say:           say,
		})
		if setupErr != nil {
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
			CloseActionReader: clientCloseActionReader(deps, closeActionFlag),
			TokenReader:       func() string { return engine.TokenOnDisk(deps.Home) },
		},
		clientshell.RunOptions{
			// `window=not (no_window or url_only)`：`--url-only` 天然不开窗。
			Window:                !(noWindow || urlOnly),
			Tray:                  tray,
			Block:                 true,
			StopOnExit:            false,
			StopEngineAfterWindow: stopOnExit,
			CloseAction:           clientCloseActionInitial(appConfig, closeActionFlag),
			URLOnly:               urlOnly,
			CheckUpdate:           checkUpdate,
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

func clientCloseActionFlag(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", false
	}
	return clientshell.NormalizeCloseAction(raw)
}

func clientCloseActionInitial(config map[string]any, flag string) string {
	if action, _ := clientCloseActionFlag(flag); action != "" {
		return action
	}
	action, _ := clientshell.CloseActionOf(config)
	return action
}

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
			return clientshell.CloseActionTray, true
		}
		return clientshell.CloseActionOf(config)
	}
}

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

type engineInfoAdapter struct{ info *engine.Info }

func (a engineInfoAdapter) BaseURL() string { return a.info.BaseURL() }
func (a engineInfoAdapter) Token() string   { return a.info.Token }

func systemClient(depsOut *Deps, ctx systemFacts) {
	capsDeps := capabilities.System(capabilities.SystemOptions{
		Version: ctx.Version, Home: ctx.Home, GateEnv: ctx.Environ,
	})
	releaseDeps := release.System(release.SystemOptions{GateEnv: ctx.Environ})

	shellDeps := clientshell.System(clientshell.SystemOptions{
		GateEnv: ctx.Environ,
		EngineStart: func(config map[string]any) (clientshell.EngineInfo, error) {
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
		shell = clientShellOptions(shell, ctx, shellDeps.Browser)
		if shell.DiagExport == nil {
			shell.DiagExport = clientDiagExport(*depsOut, ctx)
		}
		instance := clientshell.NewShell(shellDeps, shell)
		session, err := instance.Run(run)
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

var errNoEngineInfo = engineStartEmptyError{}

type engineStartEmptyError struct{}

func (engineStartEmptyError) Error() string {
	return "引擎启动没有报错，却没有回连接信息（`internal/engine.Start` 回了 nil）" +
		"—— 客户端壳拿不到界地址，这一步**没做成**"
}
