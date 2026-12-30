package cli

import (
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/web"
)

// ── `diagnose` / `resume` / `up`（第十二批 · S2 轨）────────────────────────────
//
// 三条命令**共用同一份命令体**（参考实现 `cli/main.py::_run_diagnose`，822–955）：
//
//	diagnose(location, --yes)                         → mission=""
//	resume(session_id, --yes)                         → 先读会话记录，再 mission=""
//	up(location, --yes, --deploy-dir/--port/--deploy-mode) → mission="bringup"
//
// `mission == ""`（排障）**不碰** bringup 那四块（部署要求确认 / 形态冲突 / 部署前自检门 /
// 部署预检表）—— 所以 `diagnose` / `resume` 是这一组里最便宜的两条。
//
// # 拆到命令体与钩子的哪一半（**顺序是契约**）
//
// 命令体（本文件）做参考实现 828–905 行那一段的**可打印部分**：
//
//	① load_config（失败 → 红字 + 1）；
//	② `web.Normalize(deploy_mode or cfg["deploy"]["mode"])`（非法 → 红字 + 1）；
//	③（bringup）部署要求确认 `_deploy_options_flow`；
//	④ `prepare_project(location, dest_dir=…)`（四类异常 → 「项目接入失败: …」+ 1）；
//	⑤（bringup）形态冲突 → 明说 + 1；冲突说明那句「改动：deployfix config set deploy.mode=auto…」；
//	⑥（bringup 且 mode != auto）「部署方式：<中文说明>」；
//	⑦ `collect_env` → **项目画像表** → 逐条 `⚠ warning`；
//	⑧（非 bringup）`deploy_method == "unknown"` → 红字 + 1；
//	⑨ 再读一次配置（参考实现真的读了两次 —— 第二次读到的才交给会话）；
//	⑩（bringup）部署前自检闸门 `_selfcheck_gate`：False → + 1（不进循环）；
//	⑪ `agent.StartSession`（建会话目录，挂 `DEPLOYFIX_AGENT_ALLOW_WRITE`）；
//	⑫ `deploy_method == "local"` 的依赖编排（失败只 `⚠ 依赖编排跳过`，不阻断）；
//	⑬（bringup）部署预检表 `_preflight_table`；
//	⑭ 那句话（`开始诊断（Agent 循环）：` / `开始部署（Agent 循环）：目标 = 成功部署并运行`）；
//	⑮ `AgentSessionRun`：装配本地会话 → 前台跑完 → 终局面板 → **finally 收尾**。
//
// # 三处**有意差异**（都登记在 docs_section，不是"顺手优化"）
//
//  1. **`开始诊断` 那句话的位置**：参考实现打在 LLM 网关**建成之后**；Go 侧网关的建立
//     在 `web.RunSession` 里面（拿不到"建成"这一刻）⇒ 这句话打在进会话**之前**。
//     可见差别只出现在"网关建不起来"那一档：本层会先打这句话、再打错误（参考实现只打错误）。
//  2. **自检闸门与依赖编排会各跑两遍**：`up` 的命令体按参考实现做一次，而
//     `web.RunSession`（Web 那条路）本身也做这两件事 ⇒ 会话里会再做一次。
//     两边都**幂等**（自检第一次已自动修复、依赖已在跑），第二次都应当直接通过；
//     但多花的时间与"第二次报了新阻断"这条边界是 Go 侧独有的（`BLOCKED` 终态 → 退出码 1）。
//  3. **`write_bg_pids` 不在命令行里重做**：`web.RunSession` 收尾时已经用**真 pids** 写了
//     `<sessionDir>/bg_pids.json`（与 `gc.WriteBGPIDs` 同一形状）；本层若再调
//     `agent.FinalizeSession(..., nil, …)` 会把那份真清单**覆盖成空**
//     （`gc.WriteBGPIDs` 无条件覆写）。所以本层只做 `finally` 的**另一半**
//     （`prune_sessions`），见 `system_session.go::finalizeLocalSession`。
//
// # 一处**原语缺口**（如实留档）
//
// `_deploy_options_flow` 的 `dopt.normalize(..., base_dir=os.getcwd())`：`internal/cli`
// **一个机器原语都不许持有**（`TestLayerOwnsNoPrimitive` 连 `os` 都禁）⇒ 本层拿不到
// `os.getcwd()`。生产装配用 `SystemOptions.BaseDir`（入口给；空 = 不接基目录 ⇒
// `--deploy-dir` 给**相对路径**时原样保留，而不是接到 cwd 上）。绝对路径不受影响。

// runDiagnoseRequest 是三条命令体折出来的同一份输入。
type runDiagnoseRequest struct {
	// Location 项目位置（目录或 git URL）。
	Location string
	// Yes `--yes`（非交互：自动批准 —— **T3 危险操作仍然不放行**，二道闸在 `internal/ui`）。
	Yes bool
	// Mission ""=排障 | "bringup"=部署托底。
	Mission string
	// ResumeID 续诊的上一会话 id（"" = 不是续诊）。
	ResumeID string
	// DeployDir / Port / DeployMode 是 `up` 的三个部署要求入参（原样字符串）。
	DeployDir  string
	Port       string
	DeployMode string
}

// commandDiagnose `cli/main.py::diagnose`（117–123）：接入项目并跑 Agent 诊断循环。
func commandDiagnose(deps Deps, values map[string][]string) int {
	return runDiagnose(deps, runDiagnoseRequest{
		Location: firstValue(values, "location"),
		Yes:      flagValue(values, "yes"),
	})
}

// commandResume `cli/main.py::resume`（807–819）：续诊（新会话，旧结论作种子上下文）。
func commandResume(deps Deps, values map[string][]string) int {
	sessionID := firstValue(values, "session_id")
	record, err := deps.SessionGet(sessionID)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if record == nil {
		// `console.print(f"[red]会话不存在: {session_id}[/red]")` + `raise typer.Exit(code=1)`。
		writeConsole(deps, "会话不存在: "+sessionID+"\n")
		return ExitBusiness
	}
	writeConsole(deps, "续诊自 "+sessionID+"（"+reportString(record, "state")+"）—— 项目: "+
		reportString(record, "project_root")+"\n")
	return runDiagnose(deps, runDiagnoseRequest{
		Location: reportString(record, "project_root"),
		Yes:      flagValue(values, "yes"),
		ResumeID: sessionID,
	})
}

// commandUp `cli/main.py::up`（154–167）：部署托底（环境预检 → 部署并验证；失败转排障）。
//
// v0.56.156 起多一条：位置参数恰好是 `demo`（且这个路径真不存在）时，先用内置样例
// （`internal/demo`）落地再照常走 —— 零命令树改动，见那个包的注释。
func commandUp(deps Deps, values map[string][]string) int {
	location := firstValue(values, "location")
	if resolved, ok := demoLocation(deps, location); ok {
		writeConsole(deps, "内置样例已就绪："+resolved+"（`deployfix up demo`）\n")
		location = resolved
	}
	return runDiagnose(deps, runDiagnoseRequest{
		Location:   location,
		Yes:        flagValue(values, "yes"),
		Mission:    "bringup",
		DeployDir:  stringValue(values, "deploy_dir", ""),
		Port:       stringValue(values, "port", ""),
		DeployMode: stringValue(values, "deploy_mode", ""),
	})
}

// runDiagnose 是 `_run_diagnose`（822–955）里"命令体那一半"的逐字对位。
func runDiagnose(deps Deps, req runDiagnoseRequest) int {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	mode, err := web.Normalize(deployModeValue(req.DeployMode, appConfig))
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}

	// ③（bringup）部署前先确认「部署到哪个目录 / 对外哪个端口」（与 Web 客户端同一个通道）。
	deployOptions := (*pyjson.Object)(nil)
	if req.Mission == "bringup" {
		opts, code := deployOptionsFlow(deps, req, appConfig)
		if code != ExitOK {
			return code
		}
		deployOptions = opts
	}

	// ④ 项目接入（`dest_dir` 就是用户确认的部署目录 —— git URL 的克隆目标）。
	var destDir *string
	if value, present := objectGet(deployOptions, "deploy_dir"); present {
		if text, ok := value.(string); ok && text != "" {
			destDir = &text
		}
	}
	profile, err := deps.PrepareProject(req.Location, destDir)
	if err != nil {
		// 参考实现只捕 `(FileNotFoundError, RuntimeError, FileExistsError, OSError)`；
		// Go 侧 `prepare_project` 把它们折成 error（"四类异常"这条口径在判据层），
		// 这里一律按「项目接入失败」处置（**不静默吞**）。
		writeConsole(deps, "项目接入失败: "+err.Error()+"\n")
		return ExitBusiness
	}

	// ⑤（bringup）部署方式偏好 vs 项目形态冲突 → 明说冲突并停下（**不偷偷换形态**）。
	if req.Mission == "bringup" {
		if clash := web.Conflict(mode, profile.DeployMethod); clash != "" {
			writeConsole(deps, "⚠ "+clash+"\n")
			writeConsole(deps, "改法：deployfix config set deploy.mode=auto（或 container/local），"+
				"或用 --deploy-mode 临时指定\n")
			return ExitBusiness
		}
		if mode != "auto" {
			writeConsole(deps, "部署方式："+web.ModeText[mode]+"\n")
		}
	}

	// ⑦ 项目画像（`_profile_table`）。
	environment := deps.CollectEnv()
	writeLines(deps.Stdout, RenderTable(profileTable(profile, environment), deps.width()))
	for _, warning := range profile.Warnings {
		writeConsole(deps, "⚠ "+warning+"\n")
	}
	if profile.DeployMethod == "unknown" && req.Mission != "bringup" {
		writeConsole(deps, "无法识别的部署方式；V1 支持 docker-compose / Dockerfile / 启动脚本。\n")
		return ExitBusiness
	}

	// ⑨ 再读一次配置（参考实现真的读了两次；第二次读到的才交给会话）。
	appConfig, err = deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}

	// ⑨.5 **M6 · N5：先解析执行器**（在自检闸门**之前** —— 这个顺序是判据）。
	//
	// 为什么必须在自检之前：确定性档的整条卖点是"没有 API key 的机器也能部署"，而自检的第 9 段
	// （「LLM 就绪」）在没 key / 没本地 Ollama 时是 **BLOCK + manual**，`block_on_error` 默认 true
	// ⇒ 用户**进不了部署**。对确定性档来说"缺 LLM"不是缺口而是**已知前提**，所以那一段要跳过
	// （`selfcheck.Options.SkipLLM`）。**默认路径不跳过**（agent 档照旧要 LLM，那段照跑照判）。
	//
	// 配置写错（`executor = "direkt"`）= **响亮 + 非 0**，且两条路都不走（不静默回落 agent）。
	useDirect, directSource, execErr := directExecution(appConfig, req.Mission, deps.EnvValue)
	if execErr != nil {
		writeConsole(deps, execErr.Error()+"\n")
		return ExitBusiness
	}

	// ⑩（bringup）部署前自检闸门：有无法自动修复的阻断项就不进循环。
	if req.Mission == "bringup" &&
		!selfcheckGate(deps, profile, environment, appConfig, mode, selfcheckSkipLLM(useDirect)) {
		return ExitBusiness
	}

	// ⑩.5 **M6 · N5：确定性执行档**（`[deploy].executor = "direct"`）在这里分岔。
	//
	// 位置是判据：上面那些步（加载配置 / 部署方式归一 / 部署要求确认 / 项目接入 / 形态冲突 /
	// 画像表 / 再读配置 / 自检闸门）**两条路完全共用**；下面 ⑪ 起会话与 ⑮ AgentSessionRun
	// 是"Agent 循环"那一段，正是本档要绕过的东西（不建会话目录、不调模型、不花 token）。
	//
	// **默认路径逐字节不变**：`useDirect` 只在 `executor == direct` 且 `mission == "bringup"`
	// 时为真 —— 缺键 / = agent / 诊断档 / resume 档一律走下面原路。
	if useDirect {
		return runDirectExecution(deps, DirectRunOptions{
			Profile: profile,
			Port:    deployPort(deployOptions),
			Yes:     req.Yes,
			Config:  appConfig,
			Source:  directSource,
		})
	}

	// ⑪ 起会话（目录 + 写闸门 + 续诊读记录）。
	boot, err := deps.AgentSessionStart(req.ResumeID)
	if err != nil {
		// 两条来源：`DEPLOYFIX_AGENT_ALLOW_WRITE` 关着（`GatesClosedError`，文案自带
		// 「未执行（闸门未开：…）」，**一次都没试**）与续诊记录读不到。两条都**非 0**，
		// 且都**响亮**（绝不折成"目录已建、会话跑过了"）。
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}

	// ⑫ local 形态的依赖编排（失败**不阻断**诊断 —— 参考实现整段包在 `except Exception` 里）。
	depsReady := []string{}
	if profile.DeployMethod == "local" {
		depsReady = orchestrateDeps(deps, profile, req.Yes)
	}

	// ⑬（bringup）部署预检表（比画像表多 kubectl/helm/运行时/依赖编排四行）。
	if req.Mission == "bringup" {
		writeLines(deps.Stdout, RenderTable(preflightTable(profile, environment, depsReady),
			deps.width()))
	}

	// ⑭ 进循环前那句话（mission 决定措辞）。
	if req.Mission != "bringup" {
		writeConsole(deps, "开始诊断（Agent 循环）：\n")
	} else {
		writeConsole(deps, "开始部署（Agent 循环）：目标 = 成功部署并运行\n")
	}

	// ⑮ 会话本体（装配 + 前台跑 + 终局面板 + finally 收尾）全在钩子里。
	code := deps.AgentSessionRun(AgentSessionRunOptions{
		Boot:          boot,
		Location:      req.Location,
		Mission:       req.Mission,
		DeployMode:    mode,
		DeployOptions: deployOptions,
		ResumeOf:      boot.ResumeOf,
		Yes:           req.Yes,
	})

	// ⑯（bringup）收尾体检：会话真的成功了，才轮得到「现在还是不是好的」。
	//
	// 用 `profile.Root` 而不是 `req.Location`：位置可以是 git 地址（克隆到 --deploy-dir），
	// 而承诺要给用户守着的是**磁盘上那个目录**。形态 unknown 的项目没有可探的东西，
	// 硬跑只会把「无自动探针，请人工补充」判成失败 —— 那是拿我们的占位符当用户的错。
	if code == ExitOK && req.Mission == "bringup" && profile.DeployMethod != "unknown" {
		code = postDeployCheck(deps, profile.Root, deployPort(deployOptions))
	}
	return code
}

// deployModeValue 复刻 `deploy_mode or (app_cfg.get("deploy") or {}).get("mode")`。
//
// ⚠ **不能折成 `pyStr`**：`web.Normalize(nil)` 才是 `auto`，而 `pyStr(nil)` 是 `"None"`
// —— 那会变成一个**永远非法的部署方式**（"部署方式只能是 auto / container / local（收到「None」）"）。
func deployModeValue(deployMode string, appConfig map[string]any) any {
	if deployMode != "" {
		return deployMode
	}
	section, ok := appConfig["deploy"].(map[string]any)
	if !ok {
		return nil
	}
	return section["mode"]
}

// objectGet 是 `obj["key"]`（nil 对象 → 没有）。
func objectGet(obj *pyjson.Object, key string) (any, bool) {
	if obj == nil {
		return nil, false
	}
	return obj.Get(key)
}

// orchestrateDeps 复刻 `_run_diagnose:889-902` 的依赖编排那一段。
//
// 逐字三处：检测到的依赖那句只在**非 `--yes`** 时打；`✓ 依赖就绪: <line>` 逐行；
// 失败只 `⚠ 依赖编排跳过: <类型名>: <消息>`（**不阻断诊断**）。
func orchestrateDeps(deps Deps, profile *models.ProjectProfile, yes bool) []string {
	items, err := deps.DepsDetect(profile.Root, profile.Stack, profile.DeployMethod)
	if err != nil {
		writeConsole(deps, "⚠ 依赖编排跳过: "+err.Error()+"\n")
		return nil
	}
	if len(items) > 0 && !yes {
		parts := make([]string, 0, len(items))
		for _, item := range items {
			parts = append(parts, item.Kind+":"+pyStr(int64(item.Port)))
		}
		writeConsole(deps, "检测到依赖: "+strings.Join(parts, ", ")+
			"，编排启动（生成 deployfix-deps.yml）...\n")
	}
	ready, err := deps.DepsEnsure(items, profile.Root)
	if err != nil {
		writeConsole(deps, "⚠ 依赖编排跳过: "+err.Error()+"\n")
		return nil
	}
	for _, line := range ready {
		writeConsole(deps, "✓ 依赖就绪: "+line+"\n")
	}
	return ready
}

// preflightTable 复刻 `cli/main.py::_preflight_table`（126–151）。
//
// 与 `_profile_table` 的差别就是"部署托底"要看的额外四行：`helm`/`k8s` 形态的
// kubectl / helm、该技术栈对应的运行时、以及本轮的依赖编排事实。缺口一律带
// 「（环境对齐缺口：请先安装）」那句（**颜色不进契约**，判定进）。
func preflightTable(profile *models.ProjectProfile,
	environment *envfingerprint.Fingerprint, depsReady []string) RichTable {
	table := RichTable{
		Title:      "部署预检 — " + profile.Root,
		Box:        "HEAVY_HEAD",
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		ShowHeader: true,
		Columns:    []RichColumn{{Header: "项"}, {Header: "现状", Overflow: "fold"}},
	}
	type preflightRow struct {
		name  string
		value string
		ok    bool
	}
	docker := ""
	if environment != nil && environment.DockerVersion != nil {
		docker = *environment.DockerVersion
	}
	rows := []preflightRow{
		{name: "部署方式", value: profile.DeployMethod, ok: true},
		{name: "技术栈", value: profile.Stack, ok: true},
		{name: "docker", value: orNotInstalled(docker), ok: docker != ""},
	}
	if profile.DeployMethod == "helm" || profile.DeployMethod == "k8s" {
		kubectl := fingerprintString(environment, "kubectl")
		helm := fingerprintString(environment, "helm")
		rows = append(rows,
			preflightRow{name: "kubectl", value: orNotInstalled(kubectl), ok: kubectl != ""},
			preflightRow{name: "helm", value: orNotInstalled(helm), ok: helm != ""})
	}
	if runtimeName := runtimeForStack(profile.Stack); runtimeName != "" {
		version := runtimeVersion(environment, runtimeName)
		rows = append(rows, preflightRow{name: "运行时 " + runtimeName,
			value: orNotInstalled(version), ok: version != ""})
	}
	if len(depsReady) > 0 {
		rows = append(rows, preflightRow{name: "依赖编排",
			value: strings.Join(depsReady, " · "), ok: true})
	}
	for _, row := range rows {
		value := row.value
		if !row.ok {
			value += "（环境对齐缺口：请先安装）"
		}
		table.Rows = append(table.Rows, []string{row.name, value})
	}
	return table
}

// runtimeForStack 复刻 `{"java": "java", "node": "node", "python": "python", "go": "go"}.get(stack)`。
func runtimeForStack(stack string) string {
	switch stack {
	case "java", "node", "python", "go":
		return stack
	}
	return ""
}

// runtimeVersion 复刻 `(env.runtimes or {}).get(need_rt)`。
func runtimeVersion(environment *envfingerprint.Fingerprint, name string) string {
	if environment == nil || environment.Runtimes == nil {
		return ""
	}
	value, present := environment.Runtimes.Get(name)
	if !present {
		return ""
	}
	return pyStr(value)
}

// fingerprintString 取环境指纹里三个与部署工具相关的版本（缺 → ""）。
func fingerprintString(environment *envfingerprint.Fingerprint, which string) string {
	if environment == nil {
		return ""
	}
	var value *string
	switch which {
	case "kubectl":
		value = environment.KubectlVersion
	case "helm":
		value = environment.HelmVersion
	}
	if value == nil {
		return ""
	}
	return *value
}

// orNotInstalled 复刻 `value or "未安装"`。
func orNotInstalled(value string) string {
	if value == "" {
		return "未安装"
	}
	return value
}

// selfcheckGate 复刻 `cli/main.py::_selfcheck_gate`（272–311）。
//
// 返回 false = **有无法自动修复的阻断项**，调用方**不进 Agent 循环**（省 token，也避免把
// "环境问题"误判成"部署失败"）。自检表 + 汇总 + 手工清单由 `printSelfcheck` 打
// （与 `selfcheck` 命令**同一份**渲染，`run_selfcheck.go`）。
func selfcheckGate(deps Deps, profile *models.ProjectProfile,
	environment *envfingerprint.Fingerprint, appConfig map[string]any, mode string,
	skipLLM bool) bool {
	section, _ := appConfig["selfcheck"].(map[string]any)
	if !truthyDefault(section["enabled"], true) {
		return true
	}
	composePath := ""
	if profile.ComposeFile != nil {
		composePath = *profile.ComposeFile
	}
	composePorts, composeImages := deps.SelfcheckComposeFacts(composePath)
	meta := deps.ReadProjectMeta(profile.Root)

	options := selfcheck.DefaultOptions()
	options.ProjectRoot = profile.Root
	options.Env = envFactsOf(environment)
	options.Config = appConfig
	options.ComposePath = composePath
	options.Images = metaStrings(meta, "images", composeImages)
	options.Ports = metaPorts(meta, "ports", composePorts)
	options.MemMB = metaInt(meta, "mem_mb")
	options.DiskGB = metaFloat(meta, "disk_gb")
	options.ComposeRequired = profile.DeployMethod == "compose"
	options.DeployMethod = profile.DeployMethod
	options.DeployMode = mode
	// v0.56.42：「自动」+ 容器不可用时，只有本机真有可跑的源码才降级（与 web 同源口径）。
	options.LocalViable = profile.DeployMethod == "local" || profile.DeployMethod == "script" ||
		profile.DeployMethod == "systemd" ||
		(profile.Stack != "" && profile.Stack != "unknown")
	options.AutoFix = truthyDefault(section["auto_fix"], true)
	options.AutoPull = truthyDefault(section["auto_pull"], true)
	options.AutoRemapPorts = truthyDefault(section["auto_remap_ports"], true)
	options.AutoStartDocker = truthyDefault(section["auto_start_docker"], true)
	options.PullTimeoutS = intDefault(section["pull_timeout_s"], 600)
	options.DaemonWaitS = intDefault(section["daemon_wait_s"], 120)
	options.Mirrors = mirrorRegistries(appConfig)
	// M6 · N5：确定性档跳过「LLM 就绪」（见 `selfcheck.Options.SkipLLM`）。**默认 false** ⇒
	// agent 档这一段照跑照判，金标 `selfcheck` 域一个字节都不变。
	options.SkipLLM = skipLLM
	options.Progress = func(message string) { writeConsole(deps, "⏳ "+message+"\n") }

	report := deps.SelfcheckRun(options)
	printSelfcheck(deps, report)
	if report.Blocked() && truthyDefault(section["block_on_error"], true) {
		writeConsole(deps, "已中止，未进入部署循环；完成上面的手动步骤后重新运行即可。\n")
		return false
	}
	return true
}

// truthyDefault 复刻 `cfg.get(key, fallback)`（缺键 → fallback；`any` → Python 真值）。
func truthyDefault(value any, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return truthy(value)
}

// intDefault 复刻 `int(cfg.get(key, fallback))`（缺键/坏值 → fallback）。
func intDefault(value any, fallback int) int {
	if value == nil {
		return fallback
	}
	number, ok := value.(int64)
	if !ok {
		return intNumber(value)
	}
	return int(number)
}

// deployOptionsFlow 复刻 `cli/main.py::_deploy_options_flow`（170–205）+ `_with_reuse`（208–232）。
//
// 三条路（与参考实现逐条同形）：
//
//	显式给了参数            → 直接归一（非交互场景的标准用法）；
//	没给 + `--yes` / 非 TTY → **不编造要求**，原样进 `_with_reuse`；
//	没给 + 交互 TTY         → 打默认值提示 + 两个 `typer.prompt`（回车即用默认）。
//
// ⚠ **一处登记差异**：`typer.prompt` 的 EOF 在参考实现里是 `Abort`（整个命令中止），
// 而 Go 侧的读行原语（`Deps.SetupPrompt`）把 EOF 折成空串 ⇒ 本层把**空串当"用了默认值"**
// （这正是"用户直接回车"的语义）。两档在**交互终端**上等价；差别只在"终端给了 EOF"
// 这一档：参考实现中止，本层用默认值继续。**绝不**把空串当"放行"（那是审批那条路的规矩，
// 见 `system_session.go::sessionAsk`）。
func deployOptionsFlow(deps Deps, req runDiagnoseRequest, appConfig map[string]any) (*pyjson.Object, int) {
	raw := pyjson.NewObjectFrom(
		pyjson.F("deploy_dir", req.DeployDir),
		pyjson.F("port", req.Port),
	)
	options, err := deps.DeployOptionsNormalize(raw)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return nil, ExitBusiness
	}
	if intake.IsEmpty(options) {
		interactive := deps.SetupInteractive != nil && deps.SetupInteractive()
		if req.Yes || !interactive {
			return options, ExitOK
		}
		suggestion := deps.DeployOptionsSuggest(req.Location)
		writeConsole(deps, "部署前确认（回车即用默认："+intake.Summary(suggestion)+"）\n")
		defaultDir := ""
		if value, present := objectGet(suggestion, "deploy_dir"); present {
			defaultDir = pyStr(value)
		}
		defaultPort := ""
		if value, present := objectGet(suggestion, "port"); present && value != nil {
			defaultPort = pyStr(value)
		}
		answerDir := promptWithDefault(deps, "部署到哪个目录（回车=默认；git 项目=克隆到该目录）",
			defaultDir)
		answerPort := promptWithDefault(deps, "对外用哪个端口（留空=不指定）", defaultPort)
		options, err = deps.DeployOptionsNormalize(pyjson.NewObjectFrom(
			pyjson.F("deploy_dir", answerDir), pyjson.F("port", answerPort)))
		if err != nil {
			writeConsole(deps, err.Error()+"\n")
			return nil, ExitBusiness
		}
	}
	if port, present := objectGet(options, "port"); present && port != nil {
		if number := intNumber(port); number != 0 && deps.DeployOptionsPortInUse(number) {
			value := number
			writeConsole(deps, "⚠ "+intake.PortConflict(&value, []int{value})+"\n")
		}
	}
	if !intake.IsEmpty(options) {
		writeConsole(deps, "部署要求："+intake.Summary(options)+"\n")
	}
	return reuseOptions(deps, options, req.Location), ExitOK
}

// promptWithDefault 复刻 `typer.prompt(text, default=…)`：**空输入 = 用默认值**。
func promptWithDefault(deps Deps, text string, fallback string) string {
	if deps.SetupPrompt == nil {
		return fallback
	}
	answer := strings.TrimSpace(deps.SetupPrompt(text, deps.Stdout))
	if answer == "" {
		return fallback
	}
	return answer
}

// reuseOptions 复刻 `_with_reuse`：给部署要求补上**复用事实**（探测失败一律不影响部署）。
func reuseOptions(deps Deps, options *pyjson.Object, location string) *pyjson.Object {
	summary := deps.DeployReuse(options, location)
	if summary != "" {
		writeConsole(deps, "复用提示："+summary+"\n")
	}
	return options
}

// AgentSessionRunOptions 是 `diagnose` / `resume` / `up` 交给会话层的东西。
//
// 逐项对应参考实现 `_run_diagnose` 里 `ToolContext(...)` / `Agent(...)` 那两段的输入；
// **本层不做**的那部分（ToolContext / LLM 网关 / Agent 循环 / 终局面板 / finally 收尾）
// 全在生产装配里（`system_session.go::systemSession`）。
type AgentSessionRunOptions struct {
	// Boot `agent.StartSession` 的产物（会话 id 与目录已经建好）。
	Boot agent.SessionBoot
	// Location 项目位置（与命令体交给 `prepare_project` 的那一个**同值**）。
	Location string
	// Mission ""=排障 | "bringup"=部署托底。
	Mission string
	// DeployMode **已 normalize** 的部署方式偏好。
	DeployMode string
	// DeployOptions 用户确认的部署要求（nil = 没有）。
	DeployOptions *pyjson.Object
	// ResumeOf 续诊种子（上一会话记录；nil = 不是续诊）。
	ResumeOf *pyjson.Object
	// Yes `--yes`：走 `web.TerminalPolicyOptions{Auto: true}`（**T3 仍然不放行**）。
	Yes bool
}
