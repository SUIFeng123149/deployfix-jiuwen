package web

// `/api/ask` 本体（参考实现 `src/deployfix/web/app.py::ask`，**2138–2555 行 / 418 行 / 13 条分支**）。
//
// 这一层是"自然语言入口"的最后一块：请求进来 → 意图判定 → 路径判定 → 模板匹配/落盘 →
// 确认卡 → 起会话。**判据一个字都不许自己发明** —— 该转发的一律转发到已迁的层
// （`internal/intake` / `internal/deployed` / `internal/reuse` / `internal/containerenv`），
// 本文件只负责**分支顺序**与**键序**。
//
// # 注入纪律
//
// 这一层的注入面 `AskDeps` 是**参考实现里那些"读机器 / 写机器 / 起子进程 / 出网 / 读时钟"
// 的模块级名字**的 Go 对位（19 项 + 3 项实测补上的，逐项在 `Require()` 里点名）。
// 判据分三类，缺一不可：
//
//  1. **逐项非 nil**（`Require()` panic 点名）——缺一项就是一个"静默不做"的缺口
//     （缺 `RegisterDeployed` 用户确认部署后「我的项目」里静默少一条；
//     缺 `ProbePortInUse` 确认卡永远说"端口没被占用"）；
//  2. **金标重放喂假件**（`testdata/golden/ask`）——一次真读盘 / 真写盘 / 真 bind /
//     真出网 / 真子进程都没有；
//  3. **装配层把生产原语接上**（`internal/web/web.go` 的 `Deps.Ask`）。
//
// # 保序
//
// 返回值是 `*pyjson.Object`：**键序就是响应体的字节序**（`httpapi` 走 `writeJSONOrdered`
// → `pyjson.SerializeCompact`）。参考实现的 `result` 是一个 dict 字面量 + 若干次赋值，
// 所以"哪个键先出现"完全由下面赋值的**先后**决定 —— 别为了好看重排。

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

// AskInjectionPointCount 是 `AskDeps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
//
// 账目（**逐项点名，不是算术猜**）：参考实现那一侧要顶掉的模块级名字是 **19 项**
// （`§13.15 ②` 末尾的清单）+ 实测补上的 **3 项**（`LoadConfig` = `_load_cfg()` 读
// `config.toml`；`SameOrigin` / `RemoteOf` = `_same_origin` / `_remote_of` 走 `git remote`）
// = **22 个 Python 注入面**；其中 `dopt` 那三处（`Path` / `probe_port_in_use` / `detect_port`）
// 在 Go 侧落成 `NormalizeOptions` / `EnsureDir` / `ProbePortInUse` / `DetectPort` 四条缝
// （Go 的 `Path` 面与 `FS` 面是分开的），再加上"模板注册表"这一条显式缝
// （Python 里它是模块级 `TEMPLATES`，Go 侧必须由装配层给）⇒ **25 条缝**。
const AskInjectionPointCount = 25

// AskDeps 是 `/api/ask` 这条链的注入面（生产装配见 `internal/web/web.go` 的 `Deps.Ask`）。
type AskDeps struct {
	// Home `Path.expanduser()` 的落点（生产 = 进程家目录）。
	Home string
	// LoadConfig `_load_cfg()`：读引擎配置（**读机器**；坏配置 → 空表）。
	LoadConfig func() map[string]any
	// Cwd `os.getcwd()`（`dopt.normalize(..., base_dir=…)` 的基目录）。
	Cwd func() string
	// Path `web/app.py` 模块级的 `Path(...)`。
	Path func(value string) AskPath
	// ClassifyIntent `intake.classify_intent(text, config=app_cfg)`（**真实现**；网关由
	// `intake.Deps.ClassifyGateway` 注入 —— 金标里假件只记录 messages + temperature）。
	ClassifyIntent func(text string, config map[string]any) intake.IntentDecision
	// Templates 模板注册表（`get_template` / `match_templates` / `default_params` /
	// `validate_params` 都走它 —— 那一整层已迁完，**不许在本层重造**）。
	Templates *intake.Registry
	// DefaultWorkspace `scaffold.default_workspace(config)`（`~` 那一半属于机器）。
	DefaultWorkspace func(config map[string]any) AskPath
	// GenerateProject `scaffold.generate_project(...)`（**落盘**原语）。
	GenerateProject func(tpl *intake.Template, params *intake.Params, outDir string,
		config map[string]any, force bool) (*intake.ScaffoldResult, error)
	// ReadMeta `scaffold.read_meta(root)`（读盘）。
	ReadMeta func(root string) *pyjson.Object
	// PrepareProject `discover.prepare_project(location)`（接入项目：**可能 clone**，
	// 闸门在 `internal/intake` 那一层）。
	PrepareProject func(location string) (*models.ProjectProfile, error)
	// CollectEnv `collect_env()`（环境指纹：**起子进程**）。
	CollectEnv func() *envfingerprint.Fingerprint
	// SelfcheckPayload `_selfcheck_payload(env, cfg, profile=…, deploy_mode=…)`（自检：**起子进程**）。
	SelfcheckPayload func(env *envfingerprint.Fingerprint, config map[string]any,
		profile *models.ProjectProfile, deployMode string) (any, error)
	// SpawnSession `_spawn_session(location, mission, app_cfg, deploy_options=…, deploy_mode=…)`。
	SpawnSession func(location *string, mission string, config map[string]any,
		options *pyjson.Object, deployMode string) (string, error)
	// NormalizeOptions `dopt.normalize({"deploy_dir":…, "port":…}, base_dir=…)`
	// （基目录由 `Cwd` 给；路径原语在 `internal/intake` 那一层）。
	NormalizeOptions func(raw *pyjson.Object, baseDir string) (*pyjson.Object, error)
	// EnsureDir `dopt.ensure_dir(deploy_dir)`（**建目录**）。
	EnsureDir func(path string) (string, error)
	// ProbePortInUse `dopt.probe_port_in_use(port)`（**本层唯一的真 bind 试探**）。
	ProbePortInUse func(port *int) bool
	// DetectPort `dopt.detect_port(root)`（读项目的 meta / compose / Dockerfile）。
	DetectPort func(root *string) *int
	// DetectDeployMethod `discover.detect_deploy_method(root)` → (method, compose_file)。
	DetectDeployMethod func(root string) (string, string)
	// PortConflictReport `deployed.port_conflict_report(port)`（本机监听表 + 逐 pid 取命令行）。
	PortConflictReport func(port int) *pyjson.Object
	// SameOrigin `reuse.same_origin(root, url)`（**git 子进程**：目录里的仓库是不是同一个）。
	SameOrigin func(root string, url *string) bool
	// RemoteOf `reuse.remote_of(root)`（**git 子进程**）。
	RemoteOf func(root string) string
	// ContainerEnvProbe `container_env.probe()`（**起子进程**：docker / wsl）。
	ContainerEnvProbe func() *containerenv.Env
	// LoadDeployed `deployed.load()`（读 `deployed.json`）。
	LoadDeployed func() []*registry.Item
	// ReuseInspect `reuse.inspect(root, row=…, source=…)`（只读探测：git / 构建产物 / 依赖目录）。
	ReuseInspect func(root string, opts reuse.InspectOptions) *pyjson.Object
	// RegisterDeployed `deployed.register(...)`（**写 `deployed.json`**）。
	RegisterDeployed func(opts deployed.RegisterOptions) (*registry.Item, error)
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**（含 `Home == ""`），不能装进 `any` 再判空：Go 里"值为 nil 的函数"
// 装箱进接口之后**不等于 nil**，那样整张清单会静默失效（§10.4 第 69 / 80 条）。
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

// Ask 复刻 `web/app.py::ask`（13 条分支）。
//
// `body` 是**已经过 FastAPI/pydantic 校验**的请求体（Go 侧由 `internal/httpapi` 的
// `POST /api/ask` 路由做同一套字段校验）——本函数只做业务分支。
// 返回的错误若带 `HTTPStatus()`（`*HTTPError`）→ 路由写 `{"detail": 原样文案}`。
func Ask(deps AskDeps, body *pyjson.Object) (*pyjson.Object, error) {
	deps = deps.Require()

	// ── 0. `text = (body.text or "").strip()`；空 → 400「text 不能为空」──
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

	// ── result 骨架：键序 = 参考实现的 dict 字面量顺序（`pyjson.Object` 保序）──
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
	// `warnings` 与 `result["warnings"]` 在参考实现里是**同一个 list 对象**；Go 的切片是
	// 值语义，所以每次返回前都要重新 Set 一次（`Object.Set` 对已存在的键**就地替换**，
	// 位置不变 —— 见 `pyjson` 的注释）。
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
		// v0.56.46：**"location 是 URL" ≠ "部署目标是另一台机器"** —— URL 只是"代码从哪来"，
		// 妙手会把它克隆到本机。所以 `remote` 恒为 False，`source_kind` 给界面分档。
		sourceKind := intake.LocationKind(askDeref(location))
		result.Set("source_kind", sourceKind)
		result.Set("remote", false)
		// v0.56.190（用户第 4 条："这两句文案去掉"）：**不再发 `source_note`**。
		//
		// 它改过两版都没能说清一件用户不知道的事：第一版「……是仓库地址：代码会克隆到下面这个
		// 本机目录。」复述了输入框里那个地址；第二版「这是仓库地址，不是远程机器：代码会克隆到
		// 本机。」仍在解释一个用户从「浏览…」能用、默认目录是本机路径就能看出来的事实。
		// `source_kind` 那一格**保留**（界面按它分档，且是冻结契约），只是不再配一句解释。
		return emit()
	}

	// ── 4. 项目路径：显式 project > 意图判定；不可用则给出**诚实原因** ──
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
		// v0.11.8：URL 后面的说明文字切掉（"URL 不可能含空格"）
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

	// ── 5. 与部署无关 / 没说清 → 反问，不猜着干（v0.41.0）──
	if intent == "other" {
		if location != nil || len(deps.Templates.Match(text)) > 0 {
			// 只说组件名（"redis"）或描述没被关键词命中但能匹配到内置模板 → 用户显然想装它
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
			// 参考实现这一句没有 error 面（`_selfcheck_payload` 是纯函数）；Go 侧自检
			// 可能失败（`internal/selfcheck` 的 Err），**响亮交回**而不是塞进响应体里
			// （"看着像体检过、其实没跑"是这一层最危险的形状）。
			return nil, err
		}
		result.Set("selfcheck", payload)
		return emit(), nil
	}

	// ── 7. 没路径 + 部署/排障意图 → 用内置模板建工程（参数取默认值或 body.params）──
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
			// 内置模板全是容器形态（生成的 docker-compose.yml 就是交付物）——
			// 本地模式下用它等于自相矛盾，**在落盘之前**就说清（而不是建完再拒）。
			result.Set("mode_conflict", pyjson.NewObjectFrom(
				pyjson.F("mode", mode),
				pyjson.F("deploy_method", "compose"),
				pyjson.F("message", "内置模板都是容器形态（生成 docker-compose.yml）")))
			warnings = append(warnings, "内置模板都是容器形态，与「本地部署」不适用")
			result.Set("needs_input", true)
			result.Set("kind", "clarify")
			// v0.56.190：去掉可见文案里的 markdown 星号（拼进 innerHTML 会原样显示）。
			result.Set("message", "内置组件模板是容器形态（生成 docker-compose.yml），"+
				"与「本地部署」不适用：要么把「设置 → 部署方式」改成"+
				"「自动」/「容器化部署」，要么直接给我一个能本机直跑的"+
				"项目目录。")
			return emit(), nil
		}
	}

	// v0.52.0：模板参数与语句一致性（tpl 已解析）——语句不再指向该模板则参数作废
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

	// `scaffold_now()`：**真正的落盘**（只在用户确认后 / 明确 auto_deploy=false 时调用）。
	scaffoldNow := func() error {
		reused := false
		if target.Exists() {
			if entries, err := target.ItDir(); err == nil && len(entries) > 0 {
				// 短路顺序也是契约（参考实现 `exists() and any(iterdir()) and not force`）：
				// `iterdir()` 在 `force` 之前就被调用了（金标 `calls` 里看得见）。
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
		// v0.49.0：模板自带参数先校验（必填/选项），错就当场退回前端提示，不许糊过去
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
		// ⚠ 参考实现的 `scaffold_now` 里有 `nonlocal location` —— 落盘之后**当前项目路径
		// 就是工程目录**了（第 13 步那次冲突判定读的就是这个新值）。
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
		// `answered["port"] or (generated.project.port if generated else dopt.detect_port(target))`
		// —— **短路顺序是契约**：`answered["port"]` 有值时 `detect_port` 一次都不调。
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

	// ── 8. 兜底：既没路径也没匹配到模板 → 问 ──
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

	// ── 9.5 部署方式偏好与项目形态冲突 → 明说冲突并停下（v0.44.0）──
	//  不偷偷换形态：换形态是另一件事（可能要改项目），必须让用户知情后再选。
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

	// ── 10. 部署前先问：部署到哪个目录（v0.41.0；v0.56.190 起只问目录）──
	defaultDir := pyStrOr(answeredDir)
	if defaultDir == "" && intake.IsURLSource(location) {
		// A labelled target in the request is distinct from its git source.
		// Keep it provisional until the confirmation request, so no existing
		// checkout is reused before the user approves this target.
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
	// v0.56.193（用户 m04312：git 地址才问「克隆到哪」，而且**要预填默认目录**）：
	// 改前仓库地址这一档的输入框是**空的** —— 用户必须自己拼一个本机路径出来，而「克隆到
	// 哪」本来就有个显然的答案（默认工作区 + 仓库名）。空框不是「没有默认值」，是「没替他想」。
	//
	// 取值与模板那条路同一个来源（scaffold.default_workspace，缺省 ~/deployfix-workspace）
	// + 仓库名（componentSlug，与 attach.go 同一套取法：去 .git、只留安全字符）。
	// **只有 location 是 URL 且没人指定过目录时**才走这里 —— 本地项目那条路默认值就是用户
	// 给的那个目录，不需要算。
	// v0.56.190：`defaultPort` 只是**模板部署的推荐端口**（`plan.port` 那一格要它，
	// 模板与端口强绑定：redis 就是 6379）。确认卡不再问端口 ⇒ 这里不再为"默认值"
	// 去探项目端口（`DetectPort` 那一路只为填输入框存在）。
	//
	// `deps.DetectPort` 这条注入**保留**：`api` 仍收 `port`，脚本化部署与老大厅要能用；
	// 探测本身也是 `acceptance/40` ④ 组的判据（compose ports / Dockerfile EXPOSE）。
	defaultPort := answeredPort
	if !pyTruthy(defaultPort) {
		defaultPort = askIntValue(intake.TemplateDefaultPort(tpl))
	}
	confirm := askBoolOf(body, "confirm")
	if mission == "bringup" && !confirm {
		// v0.56.190：确认卡**不再问端口**。
		//
		// 用户原话：「很多仓库是那种前后端共存的，所以只设置一个端口完全没必要，不如不指定，
		// 让 LLM 自己在部署过程中向用户提问或者直接自动指定端口」。一个端口输入框对前后端共存的
		// 仓库是**误导**：填了它，`deploy_options.port` 就成了提示词里的硬性要求
		// （`RequirementsBlock` 那段「必须让服务实际监听 X」），模型于是只敢让一个服务占那个端口；
		// 没有这一格，模型按项目实际自己定，终局报告里列多个访问地址。
		//
		// 所以这里**连 `port` 这个键都不放**：空值是"没指定"，但键在就意味着"这一格有人管"。
		result.Set("deploy_options", pyjson.NewObjectFrom(
			pyjson.F("deploy_dir", defaultDir)))
		// v0.45.0/v0.56.42：要跑容器但本机容器环境没就绪 → **在确认卡上就说清**；
		// 「自动」不等于「容器」——容器不可用时如实降级本地直跑。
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
		// v0.56.49：确认卡上就把"这次能复用上次的哪些成果"说清楚。
		reuseHint := ""
		reuseScan := askReuseReport(deps, defaultDir, askDeref(location))
		if reuseScan != nil {
			result.Set("reuse", reuseScan)
			reuseHint = askReuseHint(reuseScan)
			if reuseHint != "" {
				warnings = append(warnings, reuseHint)
			}
		}
		// v0.56.190（用户第 4 条："这两句文案去掉"）：目录那一问**不再配 hint**。
		//
		// 这一行原来写的是「项目文件落在这里；目录不存在会新建」/「目录须为空或不存在」。
		// 前者是默认值的复述（输入框里那个路径就是答案），后者是一条**已经有别处保证**的
		// 约束：目录非空时前端会就地滑出"起个名字放进去"，后端 409 也会原样回那一条 ——
		// 提前在卡上预告一条用户此刻还无法验证的规则，只会变成噪音（DESIGN.md §10）。
		// 连键都不放：空串 hint 会在卡片上占一行空白（前端是 `q.hint ? … : ""`，但金标
		// 与 API 消费方都按"键在不在"判有没有这句话）。
		// message 只留"这次会有什么不同"。
		//
		// 旧文案「点「开始部署」即按此执行（确认后妙手才会落盘、起服务）」在解释一个用户已经
		// 从按钮上看见的动作；改过一次的「确认后开始部署。」仍然是把按钮念了一遍。
		// 现在默认**不填**（卡片头只剩「部署前确认」这个标签），只有真的存在复用事实时
		// 才多那一句 —— 那是用户看不出、又会影响预期的东西。
		message := ""
		if reuseHint != "" {
			message = reuseHint
		}
		// v0.56.193（用户 m04312：**按来源决定问什么**）：目录那一问只在「真的要决定」
		// 时才出现。三种来源三种形状：
		//
		//   · 本地已有项目（path 来源，目录就在眼前）⇒ **不问**。改前这里仍然弹「部署到哪个
		//     目录？」并把用户给的那个路径填进去，外加（目录非空时）「这个目录已经有文件，
		//     起个名字放进去」—— 等于把项目改名塞进一个子目录里。用户原话是「选文件夹这块
		//     逻辑混乱」，混乱的一半就是这一问：它问的东西用户已经在上一句里答过了。
		//   · git 地址 ⇒ 问「克隆到哪」，**预填默认目录**（见上面那段：默认工作区 + 仓库名）。
		//     这一问是真有信息量的 —— 代码要落到本机某个地方，而那个地方用户没见过。
		//   · 内置模板 ⇒ 问（工程目录是这次要新建的，plan.root 只是建议值）。
		//
		// 三个字段仍然只有 deploy_dir：端口不是用户的决定（见上面那段注释），
		// 「子文件夹名」不是第二个输入框（前端在「目录非空」时就地滑出）。
		questions := []any{}
		if tpl != nil || intake.IsURLSource(location) || defaultDir == "" {
			questions = append(questions, pyjson.NewObjectFrom(
				pyjson.F("id", "deploy_dir"),
				pyjson.F("label", "部署到哪个目录？"),
				pyjson.F("value", defaultDir),
				pyjson.F("placeholder", `例如 D:\apps\demo 或 /opt/apps/demo`),
				// v0.56.43：目录类字段允许弹系统选择器（远程目标则禁用 —— 见 /pick-folder）
				pyjson.F("browse", true),
				// v0.56.190：前端据此决定要不要就地问「装进新建的子文件夹吗」。
				// 判据不是「填了值」而是「这个目录已存在且非空」—— 由 web 层现探一次给答案，
				// 前端不必再打一次 /detect（那一条要读整个项目画像，为这一个布尔不值当）。
				pyjson.F("nonempty", askDirNonEmpty(deps, defaultDir))))
		}
		// 不问目录时，卡片上得有一句「我在确认什么」—— 那一句就是**项目路径本身**
		// （不是「确认后开始部署」那种把按钮念一遍的话，DESIGN.md §10）。
		//
		// 这里**覆盖** `reuseHint` 而不是与它拼：复用事实早就在 `warnings` 里了（上面那三行），
		// 前端 `renderAsk` 会把 warnings 逐条贴成提示 —— 再写进 message 就是同一句话两遍
		// （v0.56.190 那条「一句话只说一遍」的口径）。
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
	// v0.56.49：先扫**复用事实**再登记 —— 顺序很重要：登记会把当前这次部署也写进
	// 「我的项目」，扫在登记之后就会把"刚刚这一秒的登记"当成"上次部署过"（假事实）。
	reuseDir := pyStrOr(answeredDir)
	if reuseDir == "" && !intake.IsRemote(location) {
		reuseDir = askDeref(location)
	}
	reuseScan := askReuseReport(deps, reuseDir, askDeref(location))
	// v0.56.34/v0.56.46：登记到「我的项目」（失败绝不影响部署）。
	// **git URL 不是工程目录**：只登记**用户指定的部署目录**；URL 只进 source。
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
			Root:      root,
			Form:      form,
			Entry:     compose,
			Port:      pyIntOrZero(answeredPort),
			Source:    askDeref(location),
			SessionID: "",
			// v0.56.99（P0-③）：**这一刻还没有结果**，所以 `last_result` 留空 ——
			// 改前写死 `"ok"`，于是"刚确认、还没开始部署"的行在「我的项目」里显示成
			// 部署成功；真跑挂了也不会被改写（这条 `session_id=""`，收尾回填找不到它）。
			// 口径与 `attach.go` 的"已接入，等待部署"逐字一致：没结果就是没结果。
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
			// v0.56.49：**同一个仓库的已有克隆不是错误** —— 就是"再来一次增量部署"。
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
					// v0.56.190：去掉可见文案里的 markdown 星号。
					warnings = append(warnings, "部署目录 "+deployDir+" 里已有同一个仓库的克隆 → "+
						"复用现有代码（不重新 clone）")
				}
			}
		}
		created, err := deps.EnsureDir(deployDir) // 用户已确认 → 不存在就创建
		if err != nil {
			return nil, &HTTPError{Status: 400, Message: err.Error()}
		}
		deployDir = created
	}
	// v0.56.190（bug #1）：**用户没有指定端口，就不要假装他指定了**。
	//
	// 改前这里写 `confirmedPort = answeredPort`，留空时（bringup）落到 `defaultPort` ——
	// 于是用户在确认卡上留空端口，`deploy_options.port` 仍然带着一个探到的/猜的数进提示词，
	// `RequirementsBlock` 把那一整段「必须让服务实际监听 6379、不允许静默换端口」当硬性要求
	// 灌给模型；而同一时刻 `RegisterDeployed` 记的是 `answeredPort`（空）⇒ 同一个数两个答案。
	//
	// 现在确认卡不问端口、API 仍然收（脚本那条路要能用）：只有用户**真的答了**才写这一格，
	// 没答就**连键都不出现** ⇒ 提示词里那一段整段消失，模型按项目实际自己定。
	optsDir := ""
	if mission == "bringup" {
		optsDir = deployDir
	}
	//
	// **但用户真答了端口时**，那两条端口侦察注入仍然要发挥作用（`ProbePortInUse` /
	// `PortConflictReport`：确认卡上不再问端口之后，它们唯一的调用点就在这里）——
	// 改前它们挂在确认卡上，用户填了端口就会被告知"这个端口被占了、占用者是谁"。
	// 现在确认卡不问，等于把这条提示挪到了"用户通过 API 显式给端口"的那条路上：
	// 那时用户已经做完决定，他能收到的只有一条**提醒**（不是一张卡），照样得知道。
	opts := pyjson.NewObjectFrom(pyjson.F("deploy_dir", optsDir))
	if pyTruthy(answeredPort) {
		opts.Set("port", answeredPort)
		if deps.ProbePortInUse(askIntPtr(answeredPort)) {
			port := askIntPtr(answeredPort)
			warnings = append(warnings, intake.PortConflict(port, []int{*port}))
			// v0.56.47（用户现场：新部署把**另一个已登记项目**的服务 taskkill 掉）：
			// 端口被占时把"占用者是谁、是不是妙手自己的项目"查出来 —— 让模型先问用户，
			// 而不是静默 taskkill（提示词那一段已经写着「必须先让用户选」）。
			if report := deps.PortConflictReport(*port); report != nil && report.Len() > 0 {
				result.Set("port_owner", report)
				warnings = append(warnings, pyStrOr(askObjectGet(report, "message")))
			}
		}
	}
	// v0.56.103（P1-⑤）：用户那句话里的**交付要求**要有地方落。
	//
	// 真机事故 `s9a53d4386f`：用户写了"前后端全都部署完成"，而 `text` 在这之前只被
	// `ClassifyIntent` / `Templates.Match` 用过 —— **一个字节都没进会话**（下面的
	// `SpawnSession` 签名里根本没有它）。于是模型只看到项目路径，按"把页面跑起来"收工，
	// mysql/redis 一个没配。
	//
	// 只加在**真正要起会话**的这条路上（上面 `!confirm` 那条确认卡的 `deploy_options`
	// 不带它）：未确认前那句话还可能被用户在确认卡上改，且确认卡的金标冻着两键形状。
	// `ExtractGoal` 剥不出东西就回空串 ⇒ **不写这一格**（`opts` 与首条上下文逐字节不变）。
	if goal := intake.ExtractGoal(text, location); goal != "" {
		opts.Set("goal", goal)
	}
	// v0.56.49：把"上次的成果还在不在 + 上次的环境补丁"一路带进会话上下文。
	if reuseScan != nil {
		opts.Set("reuse", reuseScan)
		result.Set("reuse", reuseScan)
		if hint := askReuseHint(reuseScan); hint != "" {
			warnings = append(warnings, hint)
		}
	}
	result.Set("deploy_options", opts)
	// v0.56.52：只对**本机目录**来源、且**真的不同**（normcase + normpath）时提示。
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

// askDeref 复刻 `str(location or "")`。
func askDeref(location *string) string {
	if location == nil {
		return ""
	}
	return *location
}

// askNilString 复刻 `location`（可能为 None）。
func askNilString(location *string) any {
	if location == nil {
		return nil
	}
	return *location
}

// askIntPtr 把 `any` 里的整数取成 `*int`（None / 非整数 → nil）。
func askIntPtr(value any) *int {
	if !pyTruthy(value) {
		return nil
	}
	number := pyIntOrZero(value)
	return &number
}

// askIntValue 复刻 `x`（`*int` → int / nil）。
func askIntValue(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

// askConfigText 复刻 `(cfg.get(section) or {}).get(key) or ""`。
func askConfigText(config map[string]any, section string, key string) string {
	inner, ok := config[section].(map[string]any)
	if !ok {
		return ""
	}
	return pyStrOr(inner[key])
}

// askObjectGet 读 `*pyjson.Object` 的字段（nil 对象 → nil）。
func askObjectGet(object *pyjson.Object, key string) any {
	if object == nil {
		return nil
	}
	value, _ := object.Get(key)
	return value
}

// askAnyList 复刻 `list(value)`（非列表 → 空表）。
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

// askParamsOf 读请求体里的 `params`（`dict[str, str]`；缺席/空表 → nil）。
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

// askGenerateDirNotEmpty 判断 `generate_project` 交回的是不是"目录已存在且非空"那一条
// （参考实现 `except FileExistsError as exc: raise HTTPException(409, …)`）。
//
// ⚠ `internal/intake` 的那个错误类型**没有导出**，也没有导出的判定函数，而本轮的边界
// 不含 `internal/intake/**` ⇒ 只能按**已冻结的文案**分类（那一句是 `templates` 域金标
// 逐字冻住的契约）。守卫：`ask_assembly_test.go::TestAskGenerateNotEmptyClassifier`
// 用真 `intake` + 假 FS **真的触发一次**那条错误来钉这个判定（文案一改守卫当场红）。
func askGenerateDirNotEmpty(err error) bool {
	if err == nil {
		return false
	}
	return strings.HasSuffix(err.Error(), askGenerateNotEmptySuffix)
}

// askGenerateNotEmptySuffix 是 `generate_project` 的 FileExistsError 文案后缀
// （`intake/generate.go` 的 `directoryNotEmptyError.Error()`）。
const askGenerateNotEmptySuffix = "已存在且非空（--force 覆盖，或换个目录）"
