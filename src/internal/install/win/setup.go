package win

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
)

// `win_setup.perform_install` / `check_prereqs` / `_write_result` / `interactive_wizard`
// 与它们的两个小助手（`default_root_from_env` 在 `args.go`）。
//
// 这一段是**安装器本体**：装文件 → 登记 ARP → 可选引导 Docker → 装完前置检查。
// 它的两条硬纪律：
//
//  1. **不重写安装**：铺文件 / 写清单 / 装后自检 / **失败回滚** 全部薄转发到
//     `install.ClientInstall`（父层那唯一一份实现，金标域 `install` 的 92 例已经冻住它，
//     含 `自检失败即回滚`）；
//  2. **不重写 Docker**：`docker_setup` 没迁 ⇒ `Deps.DockerPlan/Detect/Install` 的生产实现
//     **响亮回 `*NotMigratedError`**，绝不假装"不用管"。

// ── 结果 JSON ──────────────────────────────────────────────────────────────

// WriteResult 复刻 `win_setup._write_result`：把结果写一份 JSON
// （静默安装时看不到 stdout，验收/脚本靠这个）。
//
// 落点优先级：`--json <路径>` > `DEPLOYFIX_SETUP_RESULT`；两者都空 ⇒ **什么都不做**。
// 写失败**吞掉**（参考实现 `except OSError: pass`）—— 结果文件是给人看的，
// 写不出来不该让一次成功的安装变成失败。
//
// **闸门**：写盘本身在生产原语（`FS.WriteText` / `FS.MkdirAll`）上挂写闸门；
// 关着时静默不写（与参考实现"写不出来就算了"同形），由落痕哨兵证明"一次都没碰"。
func WriteResult(deps Deps, args *pyjson.Object, payload *pyjson.Object) {
	target := pyStr(args, OptJSON)
	if target == "" {
		target = deps.Environ("DEPLOYFIX_SETUP_RESULT")
	}
	if target == "" {
		return
	}
	text, err := pyjson.Indent(payload, "  ")
	if err != nil {
		return
	}
	_ = deps.FS.MkdirAll(parentOf(target))
	_ = deps.FS.WriteText(target, text, "")
}

// ── 装完的前置检查 ─────────────────────────────────────────────────────────

// pySpace 是 Python `\s` 的**完整**等价类（`re` 模块的 str 模式）。
//
// 为什么不能直接用 Go 的 `\s`（**这是本仓库第 4 次撞见同一族**，见 `go-lessons.md`
// 第 10 / 14 / 206 / 207 条）：Go 的 `\s` 只有 ASCII 六个字符，而 Python 的 `\s` 是
// `[ \t\n\r\f\v]` ∪ `\x1c-\x1f` ∪ `\x85` ∪ 双向类 WS/B/S ∪ 类别 Zs ——
// `"api_key\u00a0= …"`（不换行空格）在 Python 侧命中、在 Go 侧不命中。
//
// `\x1c-\x1f` 与 `\x85` 是 `str.isspace()` 为真的那几个**不可见分隔符**
// （文件/分组/记录/单元分隔符 + NEL）—— 漏掉它们就是"少一档"。
var pySpace = `[\t-\r \x{001c}-\x{001f}\x{0085}\p{Zs}\p{Zl}\p{Zp}]`

// apiKeyPattern 复刻 `re.finditer(r'api_key\s*=\s*"([^"]*)"', text)`。
var apiKeyPattern = regexp.MustCompile(`api_key` + pySpace + `*=` + pySpace + `*"([^"]*)"`)

// placeholderPrefixes 是"这只是占位符，不是真 key"的四个前缀（逐字照参考实现）。
func placeholderPrefixes() []string {
	return []string{"sk-xxx", "your", "填入", "xxx"}
}

// CheckPrereqs 复刻 `win_setup.check_prereqs`：让用户一眼看到"还缺什么、下一步做什么"。
//
// 四项都是"想正常用就会撞到"的东西：LLM key、Docker、git、引擎分发包。
// **只报事实，不猜**（参考实现的原话）。
func CheckPrereqs(deps Deps, root string) []any {
	checks := []any{}

	// ① LLM key（读 `%USERPROFILE%\.deployfix\config.toml`）。
	profile := deps.Environ("USERPROFILE")
	if profile == "" {
		profile = deps.HomeDir()
	}
	cfgPath := joinPath(profile, ".deployfix", "config.toml")
	hasKey, hasOllama := false, false
	if text, err := deps.FS.ReadText(cfgPath); err == nil {
		for _, match := range apiKeyPattern.FindAllStringSubmatch(text, -1) {
			value := strings.TrimSpace(match[1])
			if value == "" {
				continue
			}
			lower := strings.ToLower(value)
			placeholder := false
			for _, prefix := range placeholderPrefixes() {
				if strings.HasPrefix(lower, prefix) {
					placeholder = true
					break
				}
			}
			if !placeholder {
				hasKey = true
			}
		}
		hasOllama = strings.Contains(strings.ToLower(text), "ollama")
	}
	detail := "还没配置模型"
	switch {
	case hasKey:
		detail = "已配置 API key"
	case hasOllama:
		detail = "检测到本地 Ollama 配置"
	}
	fix := ""
	if !hasKey && !hasOllama {
		fix = "打开妙手 →「设置 → 模型供应商」填一个 API key（或本机启动 Ollama）"
	}
	checks = append(checks, pyjson.NewObjectFrom(
		pyjson.F("key", "llm"), pyjson.F("ok", hasKey || hasOllama),
		pyjson.F("label", "模型（LLM）"), pyjson.F("detail", detail), pyjson.F("fix", fix)))

	// ② Docker（`docker_setup.detect_docker` **未迁移** ⇒ 生产实现响亮回错）。
	dockerOK, dockerDetail := false, ""
	state, err := deps.DockerDetect()
	if err != nil {
		// 参考实现这一支是 `except Exception as exc: f"检测失败：{type(exc).__name__}"`。
		dockerDetail = "检测失败：" + deps.ErrorType(err)
	} else {
		dockerOK = pyTruthy(pyGet(state, "engine_ok"))
		if dockerOK {
			engineVersion := pyStr(state, "engine_version")
			if engineVersion == "" {
				engineVersion = "版本未知"
			}
			dockerDetail = "引擎在跑（" + engineVersion + "）"
		} else if pyTruthy(pyGet(state, "installed")) {
			dockerDetail = "已安装但引擎没在跑"
		} else {
			dockerDetail = "本机没有 Docker"
		}
	}
	dockerFix := ""
	if !dockerOK {
		// D4：提权步骤**只给可复制的命令**，不代跑。
		dockerFix = "以管理员身份重跑本安装器可自动装/启动，或用 Docker Desktop 手动启动"
	}
	checks = append(checks, pyjson.NewObjectFrom(
		pyjson.F("key", "docker"), pyjson.F("ok", dockerOK),
		pyjson.F("label", "Docker"), pyjson.F("detail", dockerDetail), pyjson.F("fix", dockerFix)))

	// ③ git。
	git := deps.Which("git")
	gitDetail := git
	gitFix := ""
	if git == "" {
		gitDetail = "PATH 上没有 git"
		gitFix = "装 Git for Windows（用于从 URL 克隆项目）"
	}
	checks = append(checks, pyjson.NewObjectFrom(
		pyjson.F("key", "git"), pyjson.F("ok", git != ""),
		pyjson.F("label", "git"), pyjson.F("detail", gitDetail), pyjson.F("fix", gitFix)))

	// ④ 引擎分发包（远程部署首次推送用）。
	bundle := ""
	bundleOK := false
	if root != "" {
		bundle = joinPath(root, "engine.zip")
		bundleOK = deps.FS.Exists(bundle)
	}
	bundleDetail := "不在安装根（只影响远程部署首次推送）"
	bundleFix := "本地部署/排障不需要它；要远程部署就把 engine.zip 放到安装根"
	if bundleOK {
		bundleDetail = bundle
		bundleFix = ""
	}
	checks = append(checks, pyjson.NewObjectFrom(
		pyjson.F("key", "engine_bundle"), pyjson.F("ok", bundleOK),
		pyjson.F("label", "引擎分发包"), pyjson.F("detail", bundleDetail),
		pyjson.F("fix", bundleFix)))

	return checks
}

// ── 安装编排（控制台与 GUI 共用这一段）────────────────────────────────────

// PerformInstallOptions 是 `perform_install` 的关键字参数。
type PerformInstallOptions struct {
	// Root 是安装根（空 ⇒ `DEPLOYFIX_SETUP_ROOT` ⇒ 默认根）。
	Root string
	// Shortcut 是"在桌面放快捷方式"。
	//
	// **订正（2026-10-08 · 第十七批 T6 轨）**：这里原先写「Windows 的 `_make_shortcut`
	// **未迁移**（`internal/install` 的 `NotMigratedModules` 第一条）」—— **两处都过时了**：
	// `_make_shortcut` 早在第十二批 V 轨就落地（`internal/install/shortcut.go` +
	// `ClientMakeShortcut`，闸门 `DEPLOYFIX_INSTALL_ALLOW_SHORTCUT`，判据 `acceptance/64`），
	// 父层那份登记表的"第一条"也已经不在（现只剩 `win_setup.unregister_arp` 一条）。
	//
	// 现在的真实形状：本层把 `Shortcut` **原样**传给父层 `ClientInstall`，父层按平台决定 ——
	// Windows 上闸门关着 ⇒ **响亮**报闸门未开（不是静默跳过）；Windows 上找不到
	// PowerShell ⇒ 照参考实现**跳过并说明**；POSIX 上照参考实现只 say 一句**不报错**。
	// 三条判据分别在 `acceptance/43` ⑤.2、`internal/install/assembly_test.go:442-466` 与本文件。
	Shortcut bool
	// Docker 三档：`""` / `"yes"` / `"no"` / `"install"`。
	Docker string
	// DryRun 是预演（一个字节都不落）。
	DryRun bool
	// Say 是进度输出（nil ⇒ 丢弃）。
	Say func(string)
	// Progress 是给界面画的**真进度条**（nil ⇒ 不上报；上报失败绝不影响安装）。
	Progress func(fraction float64, text string)
	// Cancelled 是**取消原语**（P1 新增；nil ⇒ 不可取消）—— 由调用方给一个令牌的只读面
	// （`CancelToken.Cancelled`，见 `cancel.go`）。
	//
	// 判据：参考实现里**没有**取消面（它是控制台向导，Ctrl-C 由解释器负责），
	// 所以这是 **Go 侧多出来的一格**（`setupinstall` 的 `Actions.Cancel` 要它）。
	// 语义写死在 `InstallCancelledError` 里：**落在步骤边界**，已完成的不回滚，
	// 运行中的子进程杀不掉（`internal/proc` 本轮不许动）—— **绝不假装"立刻停住了"**。
	Cancelled func() bool
	// StopRunning 是"动任何文件之前，先把**这个安装根里正在跑的妙手**停掉"那条原语
	// （nil ⇒ **整段不做**：参考实现那条路一个调用都不多做，金标的 `calls` 不受影响）。
	//
	// 为什么需要它（用户 2026-09-24 的真机现场）：客户端开着时再点安装 ⇒
	// `ClientInstall` 的「检测到既有安装，先清理」把安装根删掉一半，最后卡在正在运行的
	// `app\DeployFix\DeployFix.exe` 上（`remove …: Access is denied.`）⇒ 用户看到"没装成功"，
	// 而旧安装已经被删成了半残。参考实现也是这个形状（`shutil.rmtree(target)` 无
	// `ignore_errors`）⇒ 这是**有意差异**（见 `stoprunning.go` 的文件头）。
	//
	// 契约：回 `(停了哪些的可读描述, error)`。**回错 ⇒ 本函数立刻返回、一个文件都不删**
	// （"说不清有没有在跑"绝不当成"没有在跑"往下走）。
	StopRunning func(root string) ([]string, error)
}

// PerformInstall 复刻 `win_setup.perform_install`：装文件 + 登记 ARP + 可选引导 Docker。
//
// **返回值形状是契约**（键序逐字照参考实现的那个 dict 字面量）：
//
//	{"action": "install"|"dry-run", "ok": …, "prereqs": […], "root": …, "version": …,
//	 "files": …, "shortcut": …, "arp": …, "arp_error": …, "docker": {…}}
//
// 两条"不能静默降级"的地方：
//
//   - `ClientInstall` 报错（含**装后自检失败 → 回滚**）时本函数**把错误交回调用方**，
//     不吞成一个 `ok:false` 的假结果（参考实现里那也是异常向上抛的）；
//   - `DockerInstall` 未迁移时**不写"跳过"** —— 用户看到的是"这一步没做"的实话。
func PerformInstall(deps Deps, payload string, opts PerformInstallOptions) (*pyjson.Object, error) {
	log := opts.Say
	if log == nil {
		log = func(string) {}
	}
	step := func(fraction float64, text string) {
		if opts.Progress == nil {
			return
		}
		clamped := fraction
		if clamped < 0 {
			clamped = 0
		}
		if clamped > 1 {
			clamped = 1
		}
		opts.Progress(clamped, text)
	}

	planRoot := opts.Root
	if planRoot == "" {
		planRoot = DefaultRootFromEnv(deps)
	}

	// ── 取消面（P1）─────────────────────────────────────────────────────────
	//
	// 判据只有一处：**每一步开始之前**问一次令牌。名字逐个写死（不许用下标/常量数组遍历 ——
	// 那样 `cancellableSteps()` 的清单与源码就会各说各话）：`docker_assembly_test.go` 的
	// `TestCancelBoundariesAreCoveredByPerformInstall` 拿 `CancellableSteps()` 逐条来这里找。
	doneSteps := []string{}
	isCancelled := opts.Cancelled
	if isCancelled == nil {
		isCancelled = func() bool { return false }
	}
	checkCancel := func(step string) error {
		if isCancelled() {
			return &InstallCancelledError{Step: step, Done: append([]string{}, doneSteps...)}
		}
		doneSteps = append(doneSteps, step)
		return nil
	}

	if opts.DryRun {
		if planRoot == "" {
			planRoot = hintDefaultRoot(deps)
		}
		log("【预演】只列出将要执行的动作，什么都不改：")
		log("  · 安装到        " + planRoot)
		log("  · 桌面快捷方式  " + yesNoText(opts.Shortcut))
		dockerText := ""
		if opts.Docker != "" {
			switch opts.Docker {
			case "install":
				dockerText = "安装并启动 Docker Desktop"
			case "yes":
				dockerText = "启动 Docker Desktop 并等就绪"
			case "no":
				dockerText = "跳过 Docker（本次不动它）"
			default:
				dockerText = "跳过 Docker"
			}
		} else {
			// 没给开关：**实地探一次**再报，别写死"跳过"（Docker 可能已经在跑，
			// 也可能没装，这两种情况下"跳过"的含义完全不同）。
			plan, err := deps.DockerPlan()
			if err != nil {
				return nil, err
			}
			dockerText = "不动（当前：" + pyFmt(pyGet(plan, "message")) + "）"
		}
		log("  · Docker        " + dockerText)
		log("  · 登记到 Windows「应用和功能」（卸载不需要管理员）")
		log("  · 用户数据目录 %USERPROFILE%\\.deployfix 不会被改动")
		return pyjson.NewObjectFrom(
			pyjson.F("action", "dry-run"),
			pyjson.F("ok", true),
			pyjson.F("root", planRoot),
			pyjson.F("shortcut", opts.Shortcut),
			pyjson.F("docker", pyjson.NewObjectFrom(
				pyjson.F("requested", opts.Docker),
				pyjson.F("ok", nil),
				pyjson.F("reason", "")))), nil
	}

	installRoot := planRoot
	step(0.05, "准备安装…")
	if err := checkCancel("准备安装（铺文件）"); err != nil {
		return nil, err
	}
	// **动文件之前**先把本根里正在跑的妙手停掉（见 `PerformInstallOptions.StopRunning`）。
	// 次序是判据本身：晚一步就变成"删了一半、卡在正在运行的 exe 上"（用户 2026-09-24 现场）。
	if opts.StopRunning != nil {
		stopped, err := opts.StopRunning(installRoot)
		if err != nil {
			// **两种失败必须说两种话**（用户 2026-10-21 的现场）：只有"列到了、但停不掉"
			// 才能说「检测到妙手正在运行」；"说不清"（找不到 PowerShell / 枚举失败 / 原生
			// 枚举也不可用）说这句会把人引去关一个可能根本没开的程序 —— 那一轮用户看到的
			// 正是这句「检测到妙手正在运行」，而真相是**连看都没看到**。
			if errors.Is(err, ErrCannotTell) {
				return nil, fmt.Errorf("安装前**没法确认**妙手是否在运行（%v）——"+
					"本次安装**一个文件都没删**（先手动关掉妙手、或换个能枚举进程的环境再装）：%w",
					err, err)
			}
			return nil, fmt.Errorf("检测到妙手正在运行，但没能停掉它（%v）——"+
				"本次安装**一个文件都没删**（先把妙手关掉再装）：%w", err, err)
		}
		if len(stopped) > 0 {
			log("检测到妙手正在运行，安装前先停掉它：" + strings.Join(stopped, "、"))
		}
	}
	// `Force: false` 是**有意**的（用户 2026-10-22：「我在原来安装过 deployfix 的文件夹进行安装」）：
	//
	//   · 目标里**有我们的 install.json**（或半成品的标记）⇒ 父层照样走"检测到既有安装，先清理"
	//     这条覆盖路径 —— 覆盖安装不需要 Force；
	//   · 目标里**是别人的目录**（非空、没有安装清单、也没有我们的标记）⇒ 父层**响亮拒绝**
	//     （"已存在且不是本安装器的目录：为避免误删…"）。Force=true 会把这种目录**整个删掉**，
	//     而安装根是用户在页面上自己选的路径 —— 那是在替他删文件，不是安装。
	//
	// 参考实现（Python）那边是 `force=True`；这是 Go 侧的**有意差异**：GUI 向导永远不会
	// "强行覆盖一个别人的目录"，要那么做请走 CLI 的 `install --force`（那才是人明确说了算）。
	result, err := deps.ClientInstall(payload, install.ClientInstallOptions{
		Root:     installRoot,
		Force:    false,
		Shortcut: opts.Shortcut,
		Verify:   true,
		Timeout:  300,
		Say:      log,
	})
	if err != nil {
		return nil, err
	}
	step(0.65, "铺开产物完成，正在写清单与快捷方式…")
	if err := checkCancel("登记到「应用和功能」"); err != nil {
		return nil, err
	}
	state := deps.ClientStatus(result.Root)
	installed := pyTruthy(pyGet(state, "installed"))
	registered := false
	arpLast := ""
	if installed {
		arpResult := RegisterARP(deps, ARPOptions{
			Root:    result.Root,
			Version: pyStr(state, "version"),
			SizeKB:  pyInt(state, "size_bytes") / 1024,
		})
		registered = arpResult.Registered
		arpLast = arpResult.LastError
		log("✓ 已安装 妙手（DeployFix）v" + pyFmt(pyGet(state, "version")) + " → " + result.Root)
		if registered {
			log("  （已登记到 Windows「应用和功能」，卸载不需要管理员）")
		} else {
			reason := arpResult.LastError
			if reason == "" {
				reason = "未知原因"
			}
			log("  ⚠ 没能登记到「应用和功能」：" + reason +
				"（不影响使用；卸载仍可用 " + joinPath(result.Root, "uninstall.cmd") + "）")
		}
	}

	// 把安装器自带的引擎分发包铺到安装根 —— 界面「首次推送引擎」会自动找到它。
	if err := checkCancel("铺开引擎分发包"); err != nil {
		return nil, err
	}
	bundleSrc, hasBundle := BundledEngineZip(deps)
	if installed && hasBundle {
		target := joinPath(result.Root, "engine.zip")
		if err := deps.FS.CopyFile(bundleSrc, target); err != nil {
			log("⚠ 引擎分发包没能拷到安装根（远程部署时可手动指定路径）：" + err.Error())
		} else {
			log("✓ 引擎分发包已就位：" + target + "（远程部署首次推送时界面会自动用它）")
		}
	}

	step(0.75, "登记到「应用和功能」完成")
	dockerResult := pyjson.NewObject()
	if err := checkCancel("处理 Docker"); err != nil {
		return nil, err
	}
	if installed && (opts.Docker == "install" || opts.Docker == "yes") {
		step(0.8, "处理 Docker（装/启动并等就绪，可能要几分钟）…")
		value, err := deps.DockerInstall(log)
		if err != nil {
			// **未迁移就响亮**（绝不落成"跳过"）：用户看到的是实话。
			log("  ⚠ Docker 这一步没做：" + err.Error())
			value = pyjson.NewObjectFrom(
				pyjson.F("ok", false), pyjson.F("reason", err.Error()))
		}
		dockerResult = value
		setDefault(dockerResult, "requested", opts.Docker)
		if pyTruthy(pyGet(dockerResult, "needs_admin")) {
			// D4：提权步骤**只给可复制的命令**，不代跑。
			log("  ⚠ 需要管理员权限：以管理员身份重跑这个安装器即可装 Docker")
		}
	} else if opts.Docker == "install" && !installed {
		log("· 安装没能完成，Docker 这一步跳过")
	}

	prereqs := []any{}
	if installed {
		if err := checkCancel("装完前置检查"); err != nil {
			return nil, err
		}
		log("· 装完前置检查：")
		prereqs = CheckPrereqs(deps, result.Root)
		for _, item := range prereqs {
			row, _ := item.(*pyjson.Object)
			mark := "✖"
			if pyTruthy(pyGet(row, "ok")) {
				mark = "✔"
			}
			log("  " + mark + " " + pyStr(row, "label") + "：" + pyStr(row, "detail"))
			if !pyTruthy(pyGet(row, "ok")) && pyStr(row, "fix") != "" {
				log("     → " + pyStr(row, "fix"))
			}
		}
	}
	step(1.0, finishedText(installed))
	return pyjson.NewObjectFrom(
		pyjson.F("action", "install"),
		pyjson.F("ok", installed),
		pyjson.F("prereqs", prereqs),
		pyjson.F("root", result.Root),
		pyjson.F("version", pyStr(state, "version")),
		pyjson.F("files", pyInt(state, "file_count")),
		pyjson.F("shortcut", opts.Shortcut),
		pyjson.F("arp", registered),
		pyjson.F("arp_error", arpLast),
		pyjson.F("docker", dockerResult)), nil
}

// ── 安装向导（v0.56.17）───────────────────────────────────────────────────

// AskFunc 是一次提问（`input(prompt)`）。`err != nil` 复刻 `EOFError`
// （没有标准输入时取默认值，别自己猜）。
type AskFunc func(prompt string) (string, error)

// InteractiveWizard 复刻 `win_setup.interactive_wizard`：问清楚再装
// （安装位置 / 快捷方式 / Docker / 摘要确认）。
//
// **向导只负责"问明白"**，执行仍走 `PerformInstall` 那条被真机验证过的老路
// （参考实现的原话："不在这里做安装动作"）。
//
// 两处"用户可见文案"是契约（金标逐字冻 `say` 与 `ask` 的每一次调用）：
// 三段标题、四行摘要、以及每一问的提示语。
//
// **有意差异**：无效输入那一句 `"  请输入 y 或 n（回车 = 是）"` 参考实现走的是内建
// `print`（不是传进来的 `say`），Go 侧走 `say`（本层没有"内建 stdout"这个概念）。
// 所以**金标里不喂无效输入**，这条语义由单测 `TestAskYesNoRepromptsOnGarbage` 冻。
func InteractiveWizard(deps Deps, args *pyjson.Object, ask AskFunc, say func(string),
	dockerPlan *pyjson.Object) (*pyjson.Object, error) {
	if say == nil {
		say = func(string) {}
	}
	out := cloneObject(args)

	say("")
	say(strings.Repeat("=", 64))
	say("  妙手（DeployFix）安装向导")
	say(strings.Repeat("=", 64))
	say("  回车 = 用方括号里的默认值；输入 q 可随时取消安装。")
	say("")

	// 1) 安装位置
	defaultRoot := pyStr(out, OptRoot)
	if defaultRoot == "" {
		defaultRoot = hintDefaultRoot(deps)
	}
	say("【1/3】安装到哪个目录？")
	say("  默认：" + defaultRoot)
	say("  （装在这里的是程序本体；你的配置与会话数据放在 %USERPROFILE%\\.deployfix，卸载时保留）")
	picked := ""
	if raw, err := ask("  目录（回车用默认）> "); err == nil {
		picked = strings.Trim(strings.TrimSpace(raw), `"`)
	}
	if strings.ToLower(picked) == "q" {
		out.Set("cancelled", true)
		return out, nil
	}
	if picked == "" {
		picked = defaultRoot
	}
	out.Set(OptRoot, picked)

	// 2) 桌面快捷方式
	say("")
	say("【2/3】桌面快捷方式")
	out.Set(OptShortcut, askYesNo(say, ask, "  在桌面放一个「妙手」快捷方式？", true))

	// 3) Docker（容器化部署的前提）
	plan := dockerPlan
	if plan == nil {
		value, err := deps.DockerPlan()
		if err != nil {
			return nil, err
		}
		plan = value
	}
	kind := pyStr(plan, "kind")
	message := pyFmt(pyGet(plan, "message"))
	say("")
	say("【3/3】Docker（容器化部署需要它）")
	say("  " + message)
	// `docker` 取值三种，含义写死在这（别让后面对字符串猜语义）：
	//   "install" 没装 → 装完再启动；"yes" 装了没跑 → 只启动；"no"/"" 不动
	switch {
	case kind == "ready":
		out.Set(OptDocker, "")
		say("  → 已就绪，不用管。")
	case pyStr(out, OptDocker) == "yes":
		out.Set(OptDocker, dockerYesValue(kind))
		if kind == "install" {
			say("  → 按命令行的 --with-docker：现在安装并启动。")
		} else {
			say("  → 按命令行的 --with-docker：现在启动。")
		}
	case pyStr(out, OptDocker) == "no":
		say("  → 按命令行的 --no-docker：跳过。")
	case pyTruthy(pyGet(plan, "blocked")):
		out.Set(OptDocker, "no")
		say("  → 跳过（" + message + "）")
	default:
		verb := "现在启动 Docker 并等它就绪"
		if kind == "install" {
			verb = "现在安装 Docker Desktop（含后台服务）"
		}
		if askYesNo(say, ask, "  "+verb+"？", true) {
			out.Set(OptDocker, dockerYesValue(kind))
		} else {
			out.Set(OptDocker, "no")
			say("  → 跳过。装完也可以随时再跑一次安装器（或手动装 Docker Desktop）。")
		}
	}

	// 4) 摘要
	say("")
	say(strings.Repeat("=", 64))
	say("  将执行：")
	say("   · 安装到        " + pyStr(out, OptRoot))
	say("   · 桌面快捷方式  " + yesNoText(pyTruthy(pyGet(out, OptShortcut))))
	dockerText := map[string]string{
		"install": "安装并启动", "yes": "启动", "no": "跳过", "": "不用管（已就绪）",
	}[pyStr(out, OptDocker)]
	if dockerText == "" {
		dockerText = "跳过"
	}
	say("   · Docker        " + dockerText)
	say("   · 登记到 Windows「应用和功能」（卸载不需要管理员）")
	say(strings.Repeat("=", 64))
	if !pyTruthy(pyGet(out, OptYes)) && !askYesNo(say, ask, "  开始安装？", true) {
		out.Set("cancelled", true)
		return out, nil
	}
	return out, nil
}

// askYesNo 复刻 `win_setup._ask_yes_no`（回车 = 默认；不认的输入 → 再问一次）。
func askYesNo(say func(string), ask AskFunc, prompt string, defaultValue bool) bool {
	suffix := " [Y/n] "
	if !defaultValue {
		suffix = " [y/N] "
	}
	for {
		raw := ""
		if value, err := ask(prompt + suffix); err == nil {
			raw = strings.ToLower(strings.TrimSpace(value))
		} else {
			// 没有标准输入（CI/管道）→ 取默认。
			return defaultValue
		}
		switch raw {
		case "":
			return defaultValue
		case "y", "yes", "是", "1":
			return true
		case "n", "no", "否", "0":
			return false
		}
		word := "否"
		if defaultValue {
			word = "是"
		}
		say("  请输入 y 或 n（回车 = " + word + "）")
	}
}

// hintDefaultRoot 复刻 `_default_root_hint`：给用户看的默认安装位置。
//
// 参考实现吞掉**任何**异常回 `%LOCALAPPDATA%\DeployFix`；Go 侧同理（`recover`）。
func hintDefaultRoot(deps Deps) string {
	found := ""
	func() {
		defer func() {
			if recover() != nil {
				found = ""
			}
		}()
		found = deps.ClientDefaultRoot("")
	}()
	if found == "" {
		return `%LOCALAPPDATA%\DeployFix`
	}
	return found
}

// dockerYesValue 复刻向导里那句 `"install" if plan["kind"] == "install" else "yes"`。
func dockerYesValue(kind string) string {
	if kind == "install" {
		return "install"
	}
	return "yes"
}

// yesNoText 复刻 `'要' if flag else '不要'`。
func yesNoText(flag bool) string {
	if flag {
		return "要"
	}
	return "不要"
}

// finishedText 复刻 `"完成" if installed else "失败"`。
func finishedText(installed bool) string {
	if installed {
		return "完成"
	}
	return "失败"
}

// pyFmt 复刻 f-string 里的 `{value}`（`None` / `True` / `False` 的那三档是 Python 的写法）。
func pyFmt(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return typed
	case int64:
		return strconv.FormatInt(typed, 10)
	case json.Number:
		return typed.String()
	case float64:
		return pyjson.FormatRepr(typed)
	case *pyjson.Object:
		return "<dict>"
	case []any:
		return "<list>"
	}
	return ""
}

// cloneObject 复刻 `out = dict(args)`（**保序**浅拷贝）。
func cloneObject(source *pyjson.Object) *pyjson.Object {
	out := pyjson.NewObject()
	if source == nil {
		return out
	}
	for _, field := range source.Fields() {
		out.Set(field.Key, field.Value)
	}
	return out
}

// setDefault 复刻 `dict.setdefault(key, value)`（键已存在则**什么都不做**）。
func setDefault(obj *pyjson.Object, key string, value any) {
	if _, present := obj.Get(key); present {
		return
	}
	obj.Set(key, value)
}
