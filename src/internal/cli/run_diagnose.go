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

// runDiagnoseRequest 是三条命令体折出来的同一份输入。
type runDiagnoseRequest struct {
	// Location 项目位置（目录或 git URL）。
	Location string
	Yes      bool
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

	deployOptions := (*pyjson.Object)(nil)
	if req.Mission == "bringup" {
		opts, code := deployOptionsFlow(deps, req, appConfig)
		if code != ExitOK {
			return code
		}
		deployOptions = opts
	}

	var destDir *string
	if value, present := objectGet(deployOptions, "deploy_dir"); present {
		if text, ok := value.(string); ok && text != "" {
			destDir = &text
		}
	}
	profile, err := deps.PrepareProject(req.Location, destDir)
	if err != nil {
		writeConsole(deps, "项目接入失败: "+err.Error()+"\n")
		return ExitBusiness
	}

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

	appConfig, err = deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}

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
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}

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

	if code == ExitOK && req.Mission == "bringup" && profile.DeployMethod != "unknown" {
		code = postDeployCheck(deps, profile.Root, deployPort(deployOptions))
	}
	return code
}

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

func objectGet(obj *pyjson.Object, key string) (any, bool) {
	if obj == nil {
		return nil, false
	}
	return obj.Get(key)
}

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

func runtimeForStack(stack string) string {
	switch stack {
	case "java", "node", "python", "go":
		return stack
	}
	return ""
}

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

func orNotInstalled(value string) string {
	if value == "" {
		return "未安装"
	}
	return value
}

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

func truthyDefault(value any, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return truthy(value)
}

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

func reuseOptions(deps Deps, options *pyjson.Object, location string) *pyjson.Object {
	summary := deps.DeployReuse(options, location)
	if summary != "" {
		writeConsole(deps, "复用提示："+summary+"\n")
	}
	return options
}

type AgentSessionRunOptions struct {
	// Boot `agent.StartSession` 的产物（会话 id 与目录已经建好）。
	Boot     agent.SessionBoot
	Location string
	// Mission ""=排障 | "bringup"=部署托底。
	Mission    string
	DeployMode string
	// DeployOptions 用户确认的部署要求（nil = 没有）。
	DeployOptions *pyjson.Object
	// ResumeOf 续诊种子（上一会话记录；nil = 不是续诊）。
	ResumeOf *pyjson.Object
	Yes      bool
}
