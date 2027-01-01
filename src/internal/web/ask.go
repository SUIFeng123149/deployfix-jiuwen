package web

import (
	"sort"
	"strings"

	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/deployed"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
	"deployfix/src/internal/reuse"
)

const AskInjectionPointCount = 25

type AskDeps struct {
	// Home `Path.expanduser()` 的落点（生产 = 进程家目录）。
	Home       string
	LoadConfig func() map[string]any
	// Cwd `os.getcwd()`（`dopt.normalize(..., base_dir=…)` 的基目录）。
	Cwd func() string
	// Path `web/app.py` 模块级的 `Path(...)`。
	Path           func(value string) AskPath
	ClassifyIntent func(text string, config map[string]any) intake.IntentDecision
	Templates      *intake.Registry
	// DefaultWorkspace `scaffold.default_workspace(config)`（`~` 那一半属于机器）。
	DefaultWorkspace func(config map[string]any) AskPath
	GenerateProject  func(tpl *intake.Template, params *intake.Params, outDir string,
		config map[string]any, force bool) (*intake.ScaffoldResult, error)
	// ReadMeta `scaffold.read_meta(root)`（读盘）。
	ReadMeta         func(root string) *pyjson.Object
	PrepareProject   func(location string) (*models.ProjectProfile, error)
	CollectEnv       func() *envfingerprint.Fingerprint
	SelfcheckPayload func(env *envfingerprint.Fingerprint, config map[string]any,
		profile *models.ProjectProfile, deployMode string) (any, error)
	// SpawnSession `_spawn_session(location, mission, app_cfg, deploy_options=…, deploy_mode=…)`。
	SpawnSession func(location *string, mission string, config map[string]any,
		options *pyjson.Object, deployMode string) (string, error)
	// NormalizeOptions `dopt.normalize({"deploy_dir":…, "port":…}, base_dir=…)`
	// （基目录由 `Cwd` 给；路径原语在 `internal/intake` 那一层）。
	NormalizeOptions func(raw *pyjson.Object, baseDir string) (*pyjson.Object, error)
	EnsureDir        func(path string) (string, error)
	ProbePortInUse   func(port *int) bool
	// DetectPort `dopt.detect_port(root)`（读项目的 meta / compose / Dockerfile）。
	DetectPort         func(root *string) *int
	DetectDeployMethod func(root string) (string, string)
	// PortConflictReport `deployed.port_conflict_report(port)`（本机监听表 + 逐 pid 取命令行）。
	PortConflictReport func(port int) *pyjson.Object
	SameOrigin         func(root string, url *string) bool
	RemoteOf           func(root string) string
	ContainerEnvProbe  func() *containerenv.Env
	// LoadDeployed `deployed.load()`（读 `deployed.json`）。
	LoadDeployed func() []*registry.Item
	// ReuseInspect `reuse.inspect(root, row=…, source=…)`（只读探测：git / 构建产物 / 依赖目录）。
	ReuseInspect     func(root string, opts reuse.InspectOptions) *pyjson.Object
	RegisterDeployed func(opts deployed.RegisterOptions) (*registry.Item, error)
}

func (d AskDeps) Require() AskDeps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Home == "", "Home")
	add(d.LoadConfig == nil, "LoadConfig")
	add(d.Cwd == nil, "Cwd")
	add(d.Path == nil, "Path")
	add(d.ClassifyIntent == nil, "ClassifyIntent")
	add(d.Templates == nil, "Templates")
	add(d.DefaultWorkspace == nil, "DefaultWorkspace")
	add(d.GenerateProject == nil, "GenerateProject")
	add(d.ReadMeta == nil, "ReadMeta")
	add(d.PrepareProject == nil, "PrepareProject")
	add(d.CollectEnv == nil, "CollectEnv")
	add(d.SelfcheckPayload == nil, "SelfcheckPayload")
	add(d.SpawnSession == nil, "SpawnSession")
	add(d.NormalizeOptions == nil, "NormalizeOptions")
	add(d.EnsureDir == nil, "EnsureDir")
	add(d.ProbePortInUse == nil, "ProbePortInUse")
	add(d.DetectPort == nil, "DetectPort")
	add(d.DetectDeployMethod == nil, "DetectDeployMethod")
	add(d.PortConflictReport == nil, "PortConflictReport")
	add(d.SameOrigin == nil, "SameOrigin")
	add(d.RemoteOf == nil, "RemoteOf")
	add(d.ContainerEnvProbe == nil, "ContainerEnvProbe")
	add(d.LoadDeployed == nil, "LoadDeployed")
	add(d.ReuseInspect == nil, "ReuseInspect")
	add(d.RegisterDeployed == nil, "RegisterDeployed")
	if len(missing) > 0 {
		panic("web: AskDeps 装配不全，缺：" + strings.Join(missing, "、") +
			"（这一层没有安全兜底：缺 LoadConfig 部署方式永远取默认、缺 Path 路径判定全塌、" +
			"缺 ClassifyIntent 自然语言入口永远判不出意图、缺 Templates 模板匹配为空、" +
			"缺 DefaultWorkspace 工程会落到进程当前目录、缺 GenerateProject 落盘静默不发生、" +
			"缺 ReadMeta 复用判定永远说「不是妙手生成的」、缺 PrepareProject 体检拿不到项目、" +
			"缺 CollectEnv/SelfcheckPayload 体检给不出一份真报告、缺 SpawnSession 会话永远起不来、" +
			"缺 NormalizeOptions/EnsureDir 部署目录不受控、缺 ProbePortInUse 确认卡永远说端口空着、" +
			"缺 DetectPort 端口提示永远为空、缺 DetectDeployMethod 形态冲突判不出来、" +
			"缺 PortConflictReport 端口被占时用户看不到「占用者是谁」、" +
			"缺 SameOrigin/RemoteOf 异源目录会被当成「同一个仓库」放行、" +
			"缺 ContainerEnvProbe 容器不可用时不给警示、缺 LoadDeployed/ReuseInspect 复用事实全丢、" +
			"缺 RegisterDeployed 用户确认部署后「我的项目」静默少一条；全是假结论）")
	}
	return d
}

func Ask(deps AskDeps, body *pyjson.Object) (*pyjson.Object, error) {
	deps = deps.Require()

	textValue, _ := body.Get("text")
	text := strings.TrimSpace(pyStrOr(textValue))
	if text == "" {
		return nil, &HTTPError{Status: 400, Message: "text 不能为空"}
	}

	// ── 1. `mode = dm.normalize(body.deploy_mode or cfg["deploy"]["mode"])` ──
	appCfg := deps.LoadConfig()
	modeText := ""
	if value, present := body.Get("deploy_mode"); present {
		modeText = pyStrOr(value)
	}
	if modeText == "" {
		modeText = askConfigText(appCfg, "deploy", "mode")
	}
	mode, err := Normalize(modeText)
	if err != nil {
		return nil, &HTTPError{Status: 400, Message: err.Error()}
	}

	// ── 2. `classify_intent(text, config=app_cfg)`（四向 + 降级可见）──
	decision := deps.ClassifyIntent(text, appCfg)

	// ── 3. `dopt.normalize({"deploy_dir":…, "port":…}, base_dir=os.getcwd())` ──
	projectValue, _ := body.Get("project")
	portValue, _ := body.Get("port")
	deployDirValue, _ := body.Get("deploy_dir")
	candidateDir, _ := body.Get("target_dir")
	if targetDir, ok := candidateDir.(string); ok && strings.TrimSpace(targetDir) != "" {
		deployDirValue = targetDir
	}
	answered, err := deps.NormalizeOptions(pyjson.NewObjectFrom(
		pyjson.F("deploy_dir", deployDirValue), pyjson.F("port", portValue)), deps.Cwd())
	if err != nil {
		return nil, &HTTPError{Status: 400, Message: err.Error()}
	}
	answeredDir, _ := answered.Get("deploy_dir")
	answeredPort, _ := answered.Get("port")

	warnings := []any{}
	result := pyjson.NewObjectFrom(
		pyjson.F("intent", decision.Intent),
		pyjson.F("label", decision.Label()),
		pyjson.F("confidence", decision.Confidence),
		pyjson.F("note", decision.Note),
		pyjson.F("degraded", decision.Degraded()),
		pyjson.F("degrade_reason", intake.MaskDegradeReason(decision.DegradeReason)),
		pyjson.F("deploy_mode", mode),
		pyjson.F("container_env_warning", nil),
		pyjson.F("path_problem", ""),
		pyjson.F("location", nil),
		pyjson.F("scaffolded", nil),
		pyjson.F("session_id", nil),
		pyjson.F("mission", nil),
		pyjson.F("message", ""),
		pyjson.F("needs_input", false),
		pyjson.F("kind", ""),
		pyjson.F("questions", []any{}),
		pyjson.F("warnings", warnings),
		pyjson.F("deploy_options", pyjson.NewObject()),
	)
	emit := func() *pyjson.Object {
		result.Set("warnings", warnings)
		return result
	}
	intent := decision.Intent
	var location *string

	// `ask_back(...)`：不落盘、不起会话，只回问题与默认值。
	askBack := func(questions []any, message string, kind string) *pyjson.Object {
		result.Set("needs_input", true)
		result.Set("kind", kind)
		result.Set("questions", questions)
		result.Set("message", message)
		sourceKind := intake.LocationKind(askDeref(location))
		result.Set("source_kind", sourceKind)
		result.Set("remote", false)
		return emit()
	}

	var requested *string
	if projectValue != nil {
		if item, ok := projectValue.(string); ok && item != "" {
			requested = &item
		}
	}
	if requested == nil {
		requested = decision.Location
	}
	if requested != nil {
		location = intake.NormalizeLocation(*requested)
	}
	pathProblem := ""
	if location != nil {
		ok, problem := askLocationState(deps, *location)
		if ok {
			for _, warning := range askLocationWarnings(deps, *location) {
				warnings = append(warnings, warning)
			}
		} else {
			pathProblem = problem
			location = nil
		}
	}
	result.Set("location", askNilString(location))
	result.Set("path_problem", pathProblem)

	locationQuestion := func() *pyjson.Object {
		hint := pathProblem
		if hint == "" {
			hint = "也可以直接说要装哪个组件（redis/nginx/mysql…），妙手会生成工程再部署"
		}
		return pyjson.NewObjectFrom(
			pyjson.F("id", "location"),
			pyjson.F("label", "要部署哪个项目？"),
			pyjson.F("value", ""),
			pyjson.F("placeholder", "项目目录 / git URL，例如 D:\\work\\demo、/opt/apps/demo、"+
				"https://github.com/a/b"),
			pyjson.F("hint", hint))
	}

	if intent == "other" {
		if location != nil || len(deps.Templates.Match(text)) > 0 {
			intent = "deploy"
			decision.Intent = intent
			result.Set("intent", intent)
			result.Set("label", decision.Label())
		} else {
			return askBack([]any{pyjson.NewObjectFrom(
				pyjson.F("id", "text"),
				pyjson.F("label", "你想让我做什么？"),
				pyjson.F("value", ""),
				pyjson.F("placeholder", "例如：帮我把 /opt/apps/demo 部署起来；或：装一个 redis"),
				pyjson.F("hint", "妙手只做部署与部署排障，说清目标我再动手"))},
				"这句话看不出是部署还是排障诉求，先说清楚我再动手。", "clarify"), nil
		}
	}

	// ── 6. 部署前环境体检（需要项目路径；不给就反问而不是 400）──
	if intent == "preflight" {
		if location == nil {
			return askBack([]any{locationQuestion()},
				"环境体检需要先确定是哪个项目/组件。", "clarify"), nil
		}
		profile, err := deps.PrepareProject(*location)
		if err != nil {
			return nil, &HTTPError{Status: 400, Message: "项目接入失败: " + err.Error()}
		}
		payload, err := deps.SelfcheckPayload(deps.CollectEnv(), appCfg, profile, mode)
		if err != nil {
			return nil, err
		}
		result.Set("selfcheck", payload)
		return emit(), nil
	}

	var tpl *intake.Template
	var target AskPath
	if location == nil && (intent == "deploy" || intent == "debug") {
		if value, present := body.Get("template"); present && pyTruthy(value) {
			tpl = deps.Templates.Get(pyStrOr(value))
		}
		if tpl == nil {
			if matches := deps.Templates.Match(text); len(matches) > 0 {
				tpl = matches[0].Template
			}
		}
	}
	if tpl != nil {
		var raw AskPath
		if dir := pyStrOr(answeredDir); dir != "" {
			raw = deps.Path(dir)
		} else {
			raw = deps.DefaultWorkspace(appCfg).Join(tpl.Key)
		}
		target = raw.ExpandUser(deps.Home)
		planParams := intake.DefaultParams(tpl)
		scaffoldPort := intake.ApplyScaffoldPort(answered, nil, tpl)
		for _, key := range scaffoldPort.Keys() {
			planParams.Set(key, scaffoldPort.Get(key))
		}
		planPort := answeredPort
		if !pyTruthy(planPort) {
			planPort = askIntValue(intake.TemplateDefaultPort(tpl))
		}
		result.Set("plan", pyjson.NewObjectFrom(
			pyjson.F("template", tpl.Key),
			pyjson.F("root", target.Text()),
			pyjson.F("port", planPort),
			pyjson.F("params", planParams.Object())))
		if mode == "local" {
			result.Set("mode_conflict", pyjson.NewObjectFrom(
				pyjson.F("mode", mode),
				pyjson.F("deploy_method", "compose"),
				pyjson.F("message", "内置模板都是容器形态（生成 docker-compose.yml）")))
			warnings = append(warnings, "内置模板都是容器形态，与「本地部署」不适用")
			result.Set("needs_input", true)
			result.Set("kind", "clarify")
			result.Set("message", "内置组件模板是容器形态（生成 docker-compose.yml），"+
				"与「本地部署」不适用：要么把「设置 → 部署方式」改成"+
				"「自动」/「容器化部署」，要么直接给我一个能本机直跑的"+
				"项目目录。")
			return emit(), nil
		}
	}

	bodyParams := askParamsOf(body)
	paramsDropped := ""
	if tpl != nil && bodyParams != nil && bodyParams.Len() > 0 {
		keys := map[string]bool{}
		for _, match := range deps.Templates.Match(pyTextValue(textValue)) {
			keys[match.Template.Key] = true
		}
		if len(keys) > 0 && !keys[tpl.Key] {
			sorted := make([]string, 0, len(keys))
			for key := range keys {
				sorted = append(sorted, key)
			}
			sort.Strings(sorted)
			paramsDropped = "语句里已不再匹配模板 " + tpl.Key +
				"（现在匹配到：" + strings.Join(sorted, "、") + "），" +
				"原模板参数已作废，请重新确认参数"
			bodyParams = nil
		}
	}

	scaffoldNow := func() error {
		reused := false
		if target.Exists() {
			if entries, err := target.ItDir(); err == nil && len(entries) > 0 {
				reused = !askForceOf(body)
			}
		}
		if reused {
			if meta := deps.ReadMeta(target.Text()); meta == nil || meta.Len() == 0 {
				return &HTTPError{Status: 409, Message: target.Text() +
					" 已存在且非 DeployFix 生成；传 force=true 覆盖重建，或用 project 指定已有项目"}
			}
		}
		params := intake.ApplyScaffoldPort(answered, bodyParams, tpl)
		paramErrors := intake.ValidateParams(tpl, params)
		if len(paramErrors) > 0 {
			head := ""
			if paramsDropped != "" {
				head = paramsDropped + "；请重新选模板并确认参数；"
			}
			return &HTTPError{Status: 400, Message: head + "模板参数不完整：" +
				strings.Join(paramErrors, "；")}
		}
		var generated *intake.ScaffoldResult
		if !reused {
			var generateParams *intake.Params
			if params != nil && params.Len() > 0 {
				generateParams = params
			}
			var err error
			generated, err = deps.GenerateProject(tpl, generateParams, target.Text(),
				appCfg, askForceOf(body))
			if err != nil {
				if !askGenerateDirNotEmpty(err) {
					return err
				}
				return &HTTPError{Status: 409, Message: err.Error()}
			}
		}
		meta := deps.ReadMeta(target.Text())
		targetText := target.Text()
		result.Set("location", targetText)
		location = &targetText
		var files any
		if generated != nil {
			files = pyjson.AsList(generated.Files)
		} else {
			entries, _ := target.ItDir()
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			sort.Strings(names)
			files = pyjson.AsList(names)
		}
		var images any = []any{}
		healthURL := ""
		if generated != nil {
			images = pyjson.AsList(generated.Project.Images)
			healthURL = generated.Project.HealthURL
		} else {
			if value, _ := meta.Get("images"); pyTruthy(value) {
				images = askAnyList(value)
			}
			healthURL = pyStrOr(askObjectGet(meta, "health_url"))
		}
		var port any
		switch {
		case pyTruthy(answeredPort):
			port = answeredPort
		case generated != nil:
			port = askIntValue(generated.Project.Port)
		default:
			port = askIntValue(deps.DetectPort(&targetText))
		}
		secretsPath := ""
		secretVars := []any{}
		startHint, saveHint := "", ""
		if generated != nil {
			if generated.SecretsPath != nil && *generated.SecretsPath != "" {
				secretsPath = *generated.SecretsPath
			}
			secretVars = pyjson.AsList(generated.SecretVars)
			startHint = generated.StartHint
			saveHint = generated.SaveHint
		}
		result.Set("scaffolded", pyjson.NewObjectFrom(
			pyjson.F("key", tpl.Key),
			pyjson.F("root", targetText),
			pyjson.F("files", files),
			pyjson.F("images", images),
			pyjson.F("health_url", healthURL),
			pyjson.F("port", port),
			pyjson.F("reused", reused),
			pyjson.F("params_dropped", paramsDropped),
			pyjson.F("secrets_path", secretsPath),
			pyjson.F("secret_vars", secretVars),
			pyjson.F("start_hint", startHint),
			pyjson.F("save_hint", saveHint)))
		return nil
	}

	if location == nil && tpl == nil {
		message := "还没确定要部署哪个项目：给我项目路径/URL，或说清要装哪个组件" +
			"（redis / nginx / mysql / kafka …）。"
		if intent == "debug" {
			message = "排障要先确定是哪个项目：给我项目路径或 git URL（或说清组件名）。"
		}
		return askBack([]any{locationQuestion()}, message, "clarify"), nil
	}

	// ── 9. auto_deploy=false：只准备工程，不部署（CLI/脚本用途）──
	autoDeploy, hasAutoDeploy := askOptionalBool(body, "auto_deploy")
	if hasAutoDeploy && !autoDeploy {
		if tpl != nil {
			if err := scaffoldNow(); err != nil {
				return nil, err
			}
		}
		result.Set("message", "已准备项目（auto_deploy=false，未启动会话）")
		return emit(), nil
	}

	wantDeploy := intent == "deploy"
	if hasAutoDeploy {
		wantDeploy = autoDeploy
	}
	mission := ""
	if wantDeploy {
		mission = "bringup"
	}
	result.Set("mission", mission)

	if mission == "bringup" && location != nil {
		detected := askDetectForm(deps, *location)
		clash := ""
		if detected != "" {
			clash = Conflict(mode, detected)
		}
		if clash != "" {
			result.Set("mode_conflict", pyjson.NewObjectFrom(
				pyjson.F("mode", mode), pyjson.F("deploy_method", detected),
				pyjson.F("message", clash)))
			warnings = append(warnings, clash)
			result.Set("needs_input", true)
			result.Set("kind", "clarify")
			result.Set("message", clash+"（可在「设置 → 部署方式」里改成「自动」，"+
				"或改用别的项目目录）")
			return emit(), nil
		}
	}

	defaultDir := pyStrOr(answeredDir)
	if defaultDir == "" && intake.IsURLSource(location) {
		defaultDir = intake.ExtractCloneTarget(text)
	}
	if defaultDir == "" {
		if target != nil {
			defaultDir = target.Text()
		} else if location != nil && !intake.IsURLSource(location) &&
			!intake.IsRemote(location) {
			defaultDir = askDeref(location)
		}
	}
	if defaultDir == "" && intake.IsURLSource(location) {
		defaultDir = deps.DefaultWorkspace(appCfg).
			Join(componentSlug(askDeref(location))).ExpandUser(deps.Home).Text()
	}
	defaultPort := answeredPort
	if !pyTruthy(defaultPort) {
		defaultPort = askIntValue(intake.TemplateDefaultPort(tpl))
	}
	confirm := askBoolOf(body, "confirm")
	if mission == "bringup" && !confirm {
		result.Set("deploy_options", pyjson.NewObjectFrom(
			pyjson.F("deploy_dir", defaultDir)))
		containerForm := tpl != nil
		if !containerForm {
			containerForm = IsContainerForm(askDetectForm(deps, askDeref(location)))
		}
		var caveat *pyjson.Object
		if containerForm || mode == "container" {
			caveat = askContainerEnvWarning(deps)
		}
		if caveat != nil {
			headline := pyStrOr(askObjectGet(caveat, "headline"))
			result.Set("container_env_warning", caveat)
			if mode == "container" {
				warnings = append(warnings, "容器环境未就绪："+headline+
					"（继续会在自检处停下）")
				result.Set("deploy_effective_mode", "container")
			} else {
				warnings = append(warnings, "容器环境未就绪："+headline+
					"——按「自动」将改用本地直跑；想用容器就先启动 Docker Desktop")
				result.Set("deploy_effective_mode", "local")
			}
		}
		reuseHint := ""
		reuseScan := askReuseReport(deps, defaultDir, askDeref(location))
		if reuseScan != nil {
			result.Set("reuse", reuseScan)
			reuseHint = askReuseHint(reuseScan)
			if reuseHint != "" {
				warnings = append(warnings, reuseHint)
			}
		}
		message := ""
		if reuseHint != "" {
			message = reuseHint
		}
		questions := []any{}
		if tpl != nil || intake.IsURLSource(location) || defaultDir == "" {
			questions = append(questions, pyjson.NewObjectFrom(
				pyjson.F("id", "deploy_dir"),
				pyjson.F("label", "部署到哪个目录？"),
				pyjson.F("value", defaultDir),
				pyjson.F("placeholder", `例如 D:\apps\demo 或 /opt/apps/demo`),
				pyjson.F("browse", true),
				pyjson.F("nonempty", askDirNonEmpty(deps, defaultDir))))
		}
		if len(questions) == 0 {
			message = defaultDir
		}
		return askBack(questions, message, "confirm"), nil
	}

	// ── 11. 已确认：落盘 + 起会话，把要求一路带进上下文 ──
	if tpl != nil {
		if err := scaffoldNow(); err != nil {
			return nil, err
		}
	}
	reuseDir := pyStrOr(answeredDir)
	if reuseDir == "" && !intake.IsRemote(location) {
		reuseDir = askDeref(location)
	}
	reuseScan := askReuseReport(deps, reuseDir, askDeref(location))
	root := ""
	if tpl != nil && target != nil {
		root = target.Text()
	} else {
		candidate := strings.TrimSpace(pyStrOr(answeredDir))
		if candidate == "" && askDeref(location) != "" && !intake.IsURLSource(location) {
			candidate = askDeref(location)
		}
		if !intake.IsURLSource(&candidate) {
			root = candidate
		}
	}
	if root != "" {
		_, compose := deps.DetectDeployMethod(deps.Path(root).Text())
		form := "local"
		if compose != "" {
			form = "compose"
		}
		if _, err := deps.RegisterDeployed(deployed.RegisterOptions{
			Root:        root,
			Form:        form,
			Entry:       compose,
			Port:        pyIntOrZero(answeredPort),
			Source:      askDeref(location),
			SessionID:   "",
			LastResult:  "",
			LastMessage: "已确认部署",
		}); err != nil {
			warnings = append(warnings, "「我的项目」登记失败（不影响部署）："+err.Error())
		}
	}
	if mission == "bringup" && location != nil {
		detected := askDetectForm(deps, *location)
		clash := ""
		if detected != "" {
			clash = Conflict(mode, detected)
		}
		if clash != "" {
			result.Set("mode_conflict", pyjson.NewObjectFrom(
				pyjson.F("mode", mode), pyjson.F("deploy_method", detected),
				pyjson.F("message", clash)))
			result.Set("needs_input", true)
			result.Set("kind", "clarify")
			result.Set("message", clash+"（可在「设置 → 部署方式」里改，"+
				"或改用别的项目目录）")
			return emit(), nil
		}
	}
	deployDir := reuseDir
	if mission == "bringup" && deployDir != "" {
		if intake.IsRemote(location) {
			if deps.Path(deployDir).ExpandUser(deps.Home).IsDir() {
				if entries, err := deps.Path(deployDir).ExpandUser(deps.Home).ItDir(); err == nil && len(entries) > 0 {
					if !deps.SameOrigin(deployDir, location) {
						message := "部署目录 " + deployDir + " 已存在且非空：git 项目要克隆到空目录/" +
							"新目录，请换一个目录或清空它"
						if other := deps.RemoteOf(deployDir); other != "" {
							message += "（该目录当前是另一个仓库：" + other + "）"
						}
						return nil, &HTTPError{Status: 409, Message: message}
					}
					warnings = append(warnings, "部署目录 "+deployDir+" 里已有同一个仓库的克隆 → "+
						"复用现有代码（不重新 clone）")
				}
			}
		}
		created, err := deps.EnsureDir(deployDir)
		if err != nil {
			return nil, &HTTPError{Status: 400, Message: err.Error()}
		}
		deployDir = created
	}
	optsDir := ""
	if mission == "bringup" {
		optsDir = deployDir
	}
	opts := pyjson.NewObjectFrom(pyjson.F("deploy_dir", optsDir))
	if pyTruthy(answeredPort) {
		opts.Set("port", answeredPort)
		if deps.ProbePortInUse(askIntPtr(answeredPort)) {
			port := askIntPtr(answeredPort)
			warnings = append(warnings, intake.PortConflict(port, []int{*port}))
			if report := deps.PortConflictReport(*port); report != nil && report.Len() > 0 {
				result.Set("port_owner", report)
				warnings = append(warnings, pyStrOr(askObjectGet(report, "message")))
			}
		}
	}
	if goal := intake.ExtractGoal(text, location); goal != "" {
		opts.Set("goal", goal)
	}
	if reuseScan != nil {
		opts.Set("reuse", reuseScan)
		result.Set("reuse", reuseScan)
		if hint := askReuseHint(reuseScan); hint != "" {
			warnings = append(warnings, hint)
		}
	}
	result.Set("deploy_options", opts)
	if mission == "bringup" && deployDir != "" && askDeref(location) != "" &&
		!intake.IsURLSource(location) && !askSamePath(deployDir, askDeref(location)) {
		warnings = append(warnings, "部署目录 "+deployDir+" 与项目目录 "+askDeref(location)+
			" 不同：妙手会在该目录下部署（不移动原项目文件）")
	}
	sessionID, err := deps.SpawnSession(location, mission, appCfg, opts, mode)
	if err != nil {
		return nil, err
	}
	result.Set("session_id", sessionID)
	return emit(), nil
}

// ── 小的取值助手（全部照抄 Python 的 `or` / `str()` / `in` 语义）────────────────

func askDeref(location *string) string {
	if location == nil {
		return ""
	}
	return *location
}

func askNilString(location *string) any {
	if location == nil {
		return nil
	}
	return *location
}

func askIntPtr(value any) *int {
	if !pyTruthy(value) {
		return nil
	}
	number := pyIntOrZero(value)
	return &number
}

func askIntValue(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

func askConfigText(config map[string]any, section string, key string) string {
	inner, ok := config[section].(map[string]any)
	if !ok {
		return ""
	}
	return pyStrOr(inner[key])
}

func askObjectGet(object *pyjson.Object, key string) any {
	if object == nil {
		return nil
	}
	value, _ := object.Get(key)
	return value
}

func askAnyList(value any) []any {
	switch items := value.(type) {
	case []any:
		out := make([]any, 0, len(items))
		out = append(out, items...)
		return out
	case []string:
		return pyjson.AsList(items)
	}
	return []any{}
}

func askParamsOf(body *pyjson.Object) *intake.Params {
	value, present := body.Get("params")
	if !present {
		return nil
	}
	object, ok := value.(*pyjson.Object)
	if !ok || object.Len() == 0 {
		return nil
	}
	out := intake.NewParams()
	for _, field := range object.Fields() {
		out.Set(field.Key, pyTextValue(field.Value))
	}
	return out
}

// askOptionalBool 读三态布尔（`bool | None`）：返回 (值, 键是否存在且非 None)。
func askOptionalBool(body *pyjson.Object, key string) (bool, bool) {
	value, present := body.Get(key)
	if !present || value == nil {
		return false, false
	}
	return pyTruthy(value), true
}

// askBoolOf 读带默认值的布尔（`bool = False`）。
func askBoolOf(body *pyjson.Object, key string) bool {
	value, present := body.Get(key)
	if !present || value == nil {
		return false
	}
	return pyTruthy(value)
}

// askForceOf 读 `body.force`（`bool = False`）。
func askForceOf(body *pyjson.Object) bool { return askBoolOf(body, "force") }

func askGenerateDirNotEmpty(err error) bool {
	if err == nil {
		return false
	}
	return strings.HasSuffix(err.Error(), askGenerateNotEmptySuffix)
}

// askGenerateNotEmptySuffix 是 `generate_project` 的 FileExistsError 文案后缀
// （`intake/generate.go` 的 `directoryNotEmptyError.Error()`）。
const askGenerateNotEmptySuffix = "已存在且非空（--force 覆盖，或换个目录）"
