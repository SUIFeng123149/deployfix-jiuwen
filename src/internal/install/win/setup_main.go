package win

import (
	"errors"
	"strconv"

	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
)

type PerformInstallFunc func(payload string, opts PerformInstallOptions) (*pyjson.Object, error)

type GUIRunOptions struct {
	// Defaults 是 `defaults={"root": …or"", "shortcut": True, "docker": ""}`。
	Defaults *pyjson.Object
	// DryRun 是 `dry_run=bool(args["dry_run"])`。
	DryRun     bool
	DockerPlan *pyjson.Object
	// Installer 是 `installer=perform_install`（控制台与 GUI 共用同一条安装编排）。
	Installer PerformInstallFunc
	// DiagPath 是 `diag_path=str(args["json"] or "")`。
	DiagPath string
}

type EntryOptions struct {
	Ask AskFunc
	Say func(string)
}

func Run(deps Deps, argv []string, opts EntryOptions) (int, error) {
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	ask := opts.Ask
	if ask == nil {
		ask = func(string) (string, error) { return "", errors.New("EOF") }
	}

	_ = AttachParentConsole(deps)

	args := ParseArgs(argv)

	// ── 交互式向导（双击：没给 /S 也没给 --uninstall，而且有终端）──────────────
	if !pyTruthy(pyGet(args, OptSilent)) && !pyTruthy(pyGet(args, OptUninstall)) &&
		deps.StdinIsTTY() {
		state, err := InteractiveWizard(deps, args, ask, say, nil)
		if err != nil {
			return 1, err
		}
		if pyTruthy(pyGet(state, "cancelled")) {
			say("已取消：什么都没改。")
			WriteResult(deps, args, pyjson.NewObjectFrom(pyjson.F("action", "cancelled")))
			return 0, nil
		}
		// `args.update({k: wizard_state[k] for k in ("root","shortcut","docker") if k in wizard_state})`
		for _, key := range []string{OptRoot, OptShortcut, OptDocker} {
			if value, present := state.Get(key); present {
				args.Set(key, value)
			}
		}
	}

	root := pyStr(args, OptRoot)
	if root == "" {
		root = DefaultRootFromEnv(deps)
	}

	// ── 预演（`--dry-run`，且不是卸载、也不是 GUI）────────────────────────────
	if pyTruthy(pyGet(args, OptDryRun)) && !pyTruthy(pyGet(args, OptUninstall)) &&
		!pyTruthy(pyGet(args, OptGUI)) {
		planRoot := root
		if planRoot == "" {
			planRoot = deps.ClientDefaultRoot("")
		}
		want := pyStr(args, OptDocker)
		dockerText := ""
		if want != "" {
			switch want {
			case "install":
				dockerText = "安装并启动 Docker Desktop"
			case "yes":
				dockerText = "启动 Docker Desktop 并等就绪"
			case "no":
				dockerText = "跳过 Docker"
			default:
				dockerText = "跳过 Docker"
			}
		} else {
			plan, err := deps.DockerPlan()
			if err != nil {
				return 1, err
			}
			dockerText = "不动（当前：" + pyFmtOrUnknown(pyGet(plan, "message")) + "）"
		}
		say("【预演】只打印将要做的动作，什么都不改：")
		say("  · 安装到        " + planRoot)
		say("  · 桌面快捷方式  " + yesNoText(pyTruthy(pyGet(args, OptShortcut))))
		say("  · Docker        " + dockerText)
		say("  · 登记到 Windows「应用和功能」（卸载不需要管理员）")
		say("  · 用户数据目录 %USERPROFILE%\\.deployfix 不会被改动")
		WriteResult(deps, args, pyjson.NewObjectFrom(
			pyjson.F("action", "dry-run"),
			pyjson.F("root", planRoot),
			pyjson.F("shortcut", pyTruthy(pyGet(args, OptShortcut))),
			pyjson.F("docker", pyjson.NewObjectFrom(
				pyjson.F("requested", pyStr(args, OptDocker))))))
		return 0, nil
	}

	// ── 卸载 ───────────────────────────────────────────────────────────────────
	if pyTruthy(pyGet(args, OptUninstall)) {
		purge := pyTruthy(pyGet(args, OptPurge))
		result, err := deps.ClientUninstall(install.ClientUninstallOptions{
			Root: root, Purge: purge, Say: say})
		if err != nil {
			return 1, err
		}
		_, _ = UnregisterARP(deps)
		kept := "保留"
		if purge {
			kept = "已删"
		}
		say("✓ 已卸载（数据目录" + kept + "）")
		WriteResult(deps, args, prependAction("uninstall", result))
		return 0, nil
	}

	// ── 肚子里的内嵌安装包 ─────────────────────────────────────────────────────
	payload, found := PayloadZip(deps)
	if !found {
		say("✗ 这个 Setup.exe 里没有内嵌安装包（构建方式不对）")
		WriteResult(deps, args, pyjson.NewObjectFrom(
			pyjson.F("action", "install"),
			pyjson.F("ok", false),
			pyjson.F("error", "payload missing")))
		return 2, nil
	}

	// ── 有图形界面就走 GUI 向导（`--silent` / `--console` 不走）──────────────────
	if !pyTruthy(pyGet(args, OptSilent)) && !pyTruthy(pyGet(args, OptConsole)) {
		wantGUI := pyTruthy(pyGet(args, OptGUI))
		useGUI := wantGUI
		if !wantGUI {
			available, err := deps.GUIAvailable()
			useGUI = err == nil && available
		}
		if useGUI {
			defaults := pyjson.NewObjectFrom(
				pyjson.F(OptRoot, root),
				pyjson.F(OptShortcut, true),
				pyjson.F(OptDocker, ""))
			plan, err := deps.DockerPlan()
			if err != nil {
				return 1, err
			}
			outcome, err := deps.RunGUI(payload, GUIRunOptions{
				Defaults:   defaults,
				DryRun:     pyTruthy(pyGet(args, OptDryRun)),
				DockerPlan: plan,
				Installer:  deps.PerformInstall,
				DiagPath:   pyStr(args, OptJSON),
			})
			if err != nil {
				return 1, err
			}
			WriteResult(deps, args, outcome)
			say("界面诊断：" + pyFmt(pyGet(outcome, "gui")))
			if pyTruthy(pyGet(outcome, "ok")) ||
				actionIn(pyStr(outcome, "action"), "cancelled", "dry-run") {
				return 0, nil
			}
			return 1, nil
		}
	}

	size, _ := deps.FS.StatSize(payload)
	say("· 安装包：" + baseNameOf(payload) + "（" + formatMB(size) + " MB）")
	result, err := deps.PerformInstall(payload, PerformInstallOptions{
		Root:     root,
		Shortcut: pyTruthy(pyGet(args, OptShortcut)),
		Docker:   pyStr(args, OptDocker),
		DryRun:   pyTruthy(pyGet(args, OptDryRun)),
		Say:      say,
	})
	if err != nil {
		return 1, err
	}
	WriteResult(deps, args, result)
	if pyTruthy(pyGet(result, "ok")) &&
		pyTruthy(pyGet(pyDict(result, "docker"), "needs_admin")) {
		say("提示：容器化部署需要 Docker —— 以管理员身份重跑本安装器即可自动装好。")
	}
	if pyTruthy(pyGet(result, "ok")) {
		return 0, nil
	}
	return 1, nil
}

func formatMB(size int64) string {
	return strconv.FormatFloat(float64(size)/1048576.0, 'f', 1, 64)
}

func pyFmtOrUnknown(value any) string {
	if !pyTruthy(value) {
		return "未知"
	}
	return pyFmt(value)
}

func prependAction(action string, extra *pyjson.Object) *pyjson.Object {
	out := pyjson.NewObject()
	out.Set("action", action)
	if extra == nil {
		return out
	}
	for _, field := range extra.Fields() {
		out.Set(field.Key, field.Value)
	}
	return out
}

func actionIn(action string, wanted ...string) bool {
	for _, item := range wanted {
		if action == item {
			return true
		}
	}
	return false
}
