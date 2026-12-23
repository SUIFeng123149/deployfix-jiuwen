package win

import (
	"errors"
	"strconv"

	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
)

// `win_setup.main` —— **Setup.exe 的唯一入口**（P4 第七块）。
//
// 参考实现 628 行里，P4 第五块已经把"判定与产物形状"全部落地（ARP 八个值 / 静默参数 /
// 内嵌产物认法 / winget 三件套 / 安装编排 / 向导 / 装完前置检查）；
// **`main` 那一层（≈95 行）此前只在登记表里**（`win_setup.main（命令行入口）`，
// 理由写的是"跟着 CLI 命令树一起接"）。本层把它迁进来 —— 它是**装机路径的分支编排**，
// 不是 CLI 命令体：判据（在哪一档回哪个退出码、写哪一份结果 JSON、什么时候进向导、
// 什么时候走 GUI）全部在这一层，而它们**一条都没有别的落点**。
//
// ── 三条纪律 ────────────────────────────────────────────────────────────────
//
//  1. **不许重写下面的层**：安装 / 卸载 / ARP / 内嵌产物 / 向导全部薄转发到本包与父层
//     已有那一份（`PerformInstall` / `ClientUninstall` / `UnregisterARP` / `PayloadZip` /
//     `InteractiveWizard` / `WriteResult`）。本层只决定**调谁、按什么顺序、回什么退出码**。
//  2. **未迁就响亮**：`win_setup_gui` 没迁 ⇒ `Deps.RunGUI` 的生产实现回
//     `*NotMigratedError`，`Run` 把它**原样交回调用方**（绝不落成"退到控制台"的假成功）；
//     `--gui` 显式要求走界面时尤其如此。**没有 tkinter 就退回控制台**那条语义由
//     `Deps.GUIAvailable` 的 error 通道表达（与参考实现的
//     `except Exception: use_gui = False` 逐字对应）。
//  3. **退出码是契约**（winget / 脚本按它判成败）：`0` 成功或用户取消、`1` 装失败、
//     `2` 肚子里没有内嵌安装包（`--json` 结果里那份 `payload missing` 就是为它写的）。
//
// ── 有意差异（逐条写在这里，金标按这些口径生成）────────────────────────────
//
//   - **`harden_streams()` 没有 Go 对位**（参考实现在 `main` 第一行调它，把 stdout/stderr
//     的编码错误策略设成 `replace`）：那是 CPython io 层的东西 —— Go 的 `os.Stdout`
//     直接写字节，**没有可重配的错误策略**。所以 Go 版不收这一步，
//     登记在 `notmigrated.go` 的 `NotNeededModules`（"Go 版不需要"，**不是欠账**）；
//     符号降级（`safe_text`）归 `ui/*` 那一轮（本层的输出通道是 `EntryOptions.Say`）。
//   - **`界面诊断：` 那一行**：参考实现打的是 `str(outcome.get("gui") or {})`，
//     即 **Python 的 dict repr**（`{'dpi': 96}`）。Go 侧走 `pyFmt`（dict → `<dict>`），
//     本层**不自造第二份 Python repr**（§10.4 第 133 条）⇒ 金标只用**字符串形态**的
//     `gui` 字段，dict 形态那条差异由真机验收 `acceptance/49` 断言"打出的是 `<dict>`"。
//   - **`attach_parent_console()` 的返回值**：参考实现**丢掉**它（"能接就接"），Go 侧同样丢掉。

// PerformInstallFunc 是 `perform_install` 的签名（`Run` 与 GUI 那一层都要它）。
//
// **为什么它是一条缝**（而不是在 `Run` 里直接调 `PerformInstall`）：`main` 与本包
// 其它步骤共用这一段安装编排；金标域 `winsetup` 要冻的是**入口怎么调它**
// （`root` / `shortcut` / `docker` / `dry_run` / 输出通道，以及调的**次序**），
// 而 `perform_install` 内部的行为已经由金标域 `wininstall` 的 91 例逐条冻住 ——
// 判据只有一份（与 `Deps.ClientInstall` / `Deps.ClientUninstall` 同一条口径）。
type PerformInstallFunc func(payload string, opts PerformInstallOptions) (*pyjson.Object, error)

// GUIRunOptions 是 `win_setup_gui.run_gui(...)` 的五个关键字参数（逐条对应，不合并）。
type GUIRunOptions struct {
	// Defaults 是 `defaults={"root": …or"", "shortcut": True, "docker": ""}`。
	Defaults *pyjson.Object
	// DryRun 是 `dry_run=bool(args["dry_run"])`。
	DryRun bool
	// DockerPlan 是 `docker_plan=ds2.plan_docker()`（**在调用之前**求值 —— 它没迁就响亮）。
	DockerPlan *pyjson.Object
	// Installer 是 `installer=perform_install`（控制台与 GUI 共用同一条安装编排）。
	Installer PerformInstallFunc
	// DiagPath 是 `diag_path=str(args["json"] or "")`。
	DiagPath string
}

// EntryOptions 是 `Run` 的**输入 / 输出通道**（对应参考实现从进程现场取的两样东西：
// 内建 `input` 与 `safe_print`）。
//
// **为什么不是 `Deps` 的注入点**：它们是**这次调用的**通道（与 `PerformInstallOptions.Say`
// 同一条口径），不是"这台机器的事实"。`sys.stdin.isatty()` 那种机器事实在 `Deps` 上。
type EntryOptions struct {
	// Ask 是向导的提问（对应内建 `input`）；nil ⇒ **回 EOF**（= 没有标准输入，取默认值）。
	Ask AskFunc
	// Say 是输出通道（对应 `safe_print`）；nil ⇒ 丢弃（不打印，但**判据照走**）。
	Say func(string)
}

// Run 复刻 `win_setup.main`：Setup.exe 的入口。
//
// `argv` 是**已经去掉程序名**的参数表（对应参考实现的 `sys.argv[1:]`）。
// 返回值 = `(退出码, error)`：`error` 只在"这一步没做/做不了"时非 nil
// （GUI 未迁移、Docker 计划未迁移、卸载编排报错），**退出码与它互不代替**。
func Run(deps Deps, argv []string, opts EntryOptions) (int, error) {
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	ask := opts.Ask
	if ask == nil {
		// 没有标准输入（CI / 管道）⇒ `input()` 抛 `EOFError` ⇒ 向导取默认值。
		ask = func(string) (string, error) { return "", errors.New("EOF") }
	}

	// ① 窗口版 exe 从命令行调用时接回父控制台（返回值照参考实现**丢掉**）。
	_ = AttachParentConsole(deps)

	// ② `harden_streams()`：Go 版不需要（见文件头"有意差异"第一条）。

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
	// 参考实现还有一句 `if not root: root = ""` —— 那是空串归一，**没有可观察效果**
	// （`root` 到这里已经不可能是 None），所以 Go 侧不写一句等价的空操作。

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
			// 没给开关时**实地探一次**再报（参考实现这一句**不吞异常**：探不了就响亮）。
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
		// 参考实现：`unregister_arp()` —— 返回值**丢掉**（那一步本来就是尽力而为：
		// `client_installer.uninstall` 里那一句是 `contextlib.suppress(Exception)`）。
		_, _ = UnregisterARP(deps)
		kept := "保留"
		if purge {
			kept = "已删"
		}
		say("✓ 已卸载（数据目录" + kept + "）")
		// `{"action": "uninstall", **result}` —— 键序**照抄**（action 在前）。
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
			// 参考实现：`gui_available()` 抛异常（没有 tkinter）⇒ 退回控制台。
			// Go 侧：`win_setup_gui` **没迁** ⇒ 生产实现回 `*NotMigratedError`，
			// 走的就是这一支 —— 与"打包漏了 tkinter"逐字同形。
			available, err := deps.GUIAvailable()
			useGUI = err == nil && available
		}
		if useGUI {
			defaults := pyjson.NewObjectFrom(
				pyjson.F(OptRoot, root),
				pyjson.F(OptShortcut, true),
				pyjson.F(OptDocker, ""))
			// `docker_plan=ds2.plan_docker()` 是**实参求值**，在 `run_gui` 之前；
			// 它没迁就**响亮**（绝不把"没做"折成"不用管"）。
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
				// **GUI 没迁 ⇒ 原样交回**（不静默退到控制台，也不假装界面跑过了）。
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

	// ── 控制台安装（被真机验证过的那条老路）────────────────────────────────────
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

// formatMB 复刻 f-string 的 `{size / 1048576:.1f}`。
//
// **不用 `pySizeMB`**（那是 `round(x, 1)` 的 float 语义）：`:.1f` 是"把**精确二进制值**
// 按定长一位小数格式化"，Go 的 `strconv.FormatFloat(…, 'f', 1, 64)` 与 CPython 一样
// 做正确舍入（半偶），逐字节相同。两者在 `x = k/1048576`（k 为整数）上不会撞上"精确的 .x5"
// （那要求 `k` 是 52428.8 的倍数），所以不存在歧义档。
func formatMB(size int64) string {
	return strconv.FormatFloat(float64(size)/1048576.0, 'f', 1, 64)
}

// pyFmtOrUnknown 复刻 `str(plan.get("message") or "未知")`（假值全部换成"未知"）。
func pyFmtOrUnknown(value any) string {
	if !pyTruthy(value) {
		return "未知"
	}
	return pyFmt(value)
}

// prependAction 复刻 `{"action": …, **result}`（**键序照抄**：action 在最前）。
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

// actionIn 复刻 `outcome.get("action") in ("cancelled", "dry-run")`。
func actionIn(action string, wanted ...string) bool {
	for _, item := range wanted {
		if action == item {
			return true
		}
	}
	return false
}
