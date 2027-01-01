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

var pySpace = `[\t-\r \x{001c}-\x{001f}\x{0085}\p{Zs}\p{Zl}\p{Zp}]`

var apiKeyPattern = regexp.MustCompile(`api_key` + pySpace + `*=` + pySpace + `*"([^"]*)"`)

func placeholderPrefixes() []string {
	return []string{"sk-xxx", "your", "填入", "xxx"}
}

func CheckPrereqs(deps Deps, root string) []any {
	checks := []any{}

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

	dockerOK, dockerDetail := false, ""
	state, err := deps.DockerDetect()
	if err != nil {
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
		dockerFix = "以管理员身份重跑本安装器可自动装/启动，或用 Docker Desktop 手动启动"
	}
	checks = append(checks, pyjson.NewObjectFrom(
		pyjson.F("key", "docker"), pyjson.F("ok", dockerOK),
		pyjson.F("label", "Docker"), pyjson.F("detail", dockerDetail), pyjson.F("fix", dockerFix)))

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
	Root     string
	Shortcut bool
	// Docker 三档：`""` / `"yes"` / `"no"` / `"install"`。
	Docker string
	// DryRun 是预演（一个字节都不落）。
	DryRun      bool
	Say         func(string)
	Progress    func(fraction float64, text string)
	Cancelled   func() bool
	StopRunning func(root string) ([]string, error)
}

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
	if opts.StopRunning != nil {
		stopped, err := opts.StopRunning(installRoot)
		if err != nil {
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
			log("  ⚠ Docker 这一步没做：" + err.Error())
			value = pyjson.NewObjectFrom(
				pyjson.F("ok", false), pyjson.F("reason", err.Error()))
		}
		dockerResult = value
		setDefault(dockerResult, "requested", opts.Docker)
		if pyTruthy(pyGet(dockerResult, "needs_admin")) {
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

type AskFunc func(prompt string) (string, error)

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

func dockerYesValue(kind string) string {
	if kind == "install" {
		return "install"
	}
	return "yes"
}

func yesNoText(flag bool) string {
	if flag {
		return "要"
	}
	return "不要"
}

func finishedText(installed bool) string {
	if installed {
		return "完成"
	}
	return "失败"
}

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

func setDefault(obj *pyjson.Object, key string, value any) {
	if _, present := obj.Get(key); present {
		return
	}
	obj.Set(key, value)
}
