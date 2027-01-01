package setupwizard

import (
	"io"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/selfcheck"
)

const (
	// LLMHelpURL 是"去哪拿 API key"那条出路（`LLM_HELP_URL`）。
	LLMHelpURL              = "https://platform.deepseek.com/api_keys"
	DefaultProvisionTimeout = 900
	StartStepTimeout        = 60
	NextActionLimit         = 6
)

var pkgManager = map[string]string{"windows": "winget", "macos": "brew", "linux": "apt-get"}

func PkgManager(osKey string) string { return pkgManager[osKey] }

var startCommand = map[[2]string][]string{
	{"macos", "docker"}: {"open", "-a", "Docker"},
}

// ── 三个结果类型 ─────────────────────────────────────────────────────────────

// ProvisionPlan 是一条"装容器后端"的可执行计划（能不能跑、要不要提权、命令是什么）。
type ProvisionPlan struct {
	Backend        string
	Title          string
	OSKey          string
	Command        string
	NeedsElevation bool
	Available      bool
	Licensing      string
	Detail         string
}

func (p ProvisionPlan) ToObject() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("backend", p.Backend),
		pyjson.F("title", p.Title),
		pyjson.F("os", p.OSKey),
		pyjson.F("command", p.Command),
		pyjson.F("needs_elevation", p.NeedsElevation),
		pyjson.F("available", p.Available),
		pyjson.F("licensing", p.Licensing),
		pyjson.F("detail", p.Detail),
	)
}

// StepResult 是向导一步的结论（`StepResult`）：`status` ∈ ok / warn / block / skipped。
type StepResult struct {
	Key     string
	Status  string
	Title   string
	Detail  string
	Actions []string
	// Applied 本次是否真的执行了动作（安装 / 写入配置）。
	Applied bool
	// Changed 是否改动了用户文件（config.toml）。
	Changed bool
	Extra   *pyjson.Object
}

func (s StepResult) ToObject() *pyjson.Object {
	out := pyjson.NewObjectFrom(
		pyjson.F("key", s.Key),
		pyjson.F("status", s.Status),
		pyjson.F("title", s.Title),
		pyjson.F("detail", s.Detail),
		pyjson.F("actions", pyjson.AsList(s.Actions)),
		pyjson.F("applied", s.Applied),
		pyjson.F("changed", s.Changed),
	)
	if s.Extra != nil && s.Extra.Len() > 0 {
		out.Set("extra", s.Extra)
	}
	return out
}

// SetupResult 是整条向导的结论（`SetupResult`）。
type SetupResult struct {
	Steps      []StepResult
	ConfigPath string
}

func (r *SetupResult) Blocked() bool {
	if r == nil {
		return false
	}
	for _, step := range r.Steps {
		if step.Status == "block" {
			return true
		}
	}
	return false
}

func (r *SetupResult) ToObject() *pyjson.Object {
	steps := []any{}
	next := []any{}
	if r != nil {
		for _, step := range r.Steps {
			steps = append(steps, step.ToObject())
			for _, action := range step.Actions {
				next = append(next, action)
			}
		}
	}
	if len(next) > NextActionLimit {
		next = next[:NextActionLimit]
	}
	configPath := ""
	if r != nil {
		configPath = r.ConfigPath
	}
	return pyjson.NewObjectFrom(
		pyjson.F("steps", steps),
		pyjson.F("config_path", configPath),
		pyjson.F("blocked", r.Blocked()),
		pyjson.F("next", next),
	)
}

// ── Deps（注入面）────────────────────────────────────────────────────────────

const InjectionPointCount = 12

// Deps 是这一层的全部注入点（生产用 `System()`）。
type Deps struct {
	// IsTTY `sys.stdin.isatty()`（`setup` 命令体判"能不能交互"；`--yes` / `--json` 一律只读）。
	IsTTY func() bool
	// LoadConfig `config.load_config()`（`run_setup(config=None)` 那一支）。
	LoadConfig func() (map[string]any, error)
	ConfigPath func() string
	BuildCaps  func(config map[string]any) *pyjson.Object
	LookPath   func(name string) (string, bool)
	// IsFile `os.path.isfile`（Windows+docker 那一支："探测到的路径是不是真文件"）。
	IsFile      func(path string) bool
	DesktopPath func() (string, error)
	// SetLLMAPIKey `config.set_llm_api_key(value)`（把用户粘贴的 key 写进配置文件）。
	SetLLMAPIKey func(key string) (string, error)
	RunSelfcheck func(config map[string]any, autoFix bool, progress func(string)) *selfcheck.Report
	Run          func(argv []string, timeoutSeconds int) (*proc.Result, error)
	Prompt       func(prompt string, out io.Writer) string
	GateEnv      func(string) string
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.IsTTY == nil, "IsTTY")
	add(d.LoadConfig == nil, "LoadConfig")
	add(d.ConfigPath == nil, "ConfigPath")
	add(d.BuildCaps == nil, "BuildCaps")
	add(d.LookPath == nil, "LookPath")
	add(d.IsFile == nil, "IsFile")
	add(d.DesktopPath == nil, "DesktopPath")
	add(d.SetLLMAPIKey == nil, "SetLLMAPIKey")
	add(d.RunSelfcheck == nil, "RunSelfcheck")
	add(d.Run == nil, "Run")
	add(d.Prompt == nil, "Prompt")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		sort.Strings(missing)
		panic("setupwizard: 注入点没接上：" + strings.Join(missing, "、") +
			"（`Deps.Require()` 逐项点名；没填的钩子会让向导变成**假判据**）")
	}
	return d
}

// ── 平台与安装计划 ───────────────────────────────────────────────────────────

func OSKey(system string) string {
	raw := strings.ToLower(strings.TrimSpace(system))
	switch raw {
	case "darwin", "mac", "macos", "osx":
		return "macos"
	}
	if strings.HasPrefix(raw, "win") {
		return "windows"
	}
	return "linux"
}

func BackendSpec(backend string) map[string]any {
	spec := capabilities.LoadBackends().Specs[backend]
	if spec == nil {
		return map[string]any{}
	}
	return spec
}

func BackendRow(caps *pyjson.Object, backend string) map[string]any {
	container := lookup(caps, "container")
	if pyStrOr(lookup(container, "backend")) == backend {
		return map[string]any{"present": true, "note": pyStrOr(lookup(container, "version"))}
	}
	for _, row := range asList(lookup(container, "candidates")) {
		if isTable(row) && pyStrOr(lookup(row, "backend")) == backend {
			return asMap(row)
		}
	}
	return map[string]any{}
}

func BackendTitle(caps *pyjson.Object, backend string) string {
	title := pyStrOr(BackendSpec(backend)["title"])
	if title == "" {
		return backend
	}
	return title
}

func BackendLicensing(caps *pyjson.Object, backend string) string {
	return pyStrOr(BackendSpec(backend)["licensing"])
}

func ProvisioningPlan(deps Deps, backend string, caps *pyjson.Object, system string) *ProvisionPlan {
	deps = deps.Require()
	osKey := OSKey(rawSystem(system, caps))
	spec := BackendSpec(backend)
	install := asMap(spec["install"])
	command := pyStrOr(install[osKey])
	if command == "" {
		return nil
	}
	manager := pkgManager[osKey]
	needsElevation := strings.Contains(command, "sudo") ||
		(osKey == "windows" && backend == "docker") ||
		(osKey == "macos" && strings.Contains(command, "cask"))
	binary := firstField(command)
	isCommand := false
	if binary != "" {
		_, isCommand = deps.LookPath(binary)
	}
	available := isCommand
	detail := ""
	switch {
	case !isCommand:
		detail = "该平台没有一键命令，需按说明手动处理：" + command
	case needsElevation:
		detail = "该命令需要管理员/提权：DeployFix 不代跑（sudo/UAC 超出边界），请手动执行"
	case manager != "":
		if _, found := deps.LookPath(manager); !found {
			detail = "未找到包管理器 " + manager + "：请手动安装，或改用其它后端"
			available = false
		}
	}
	return &ProvisionPlan{
		Backend: backend, Title: BackendTitle(caps, backend), OSKey: osKey, Command: command,
		NeedsElevation: needsElevation, Available: available,
		Licensing: BackendLicensing(caps, backend), Detail: detail,
	}
}

func StartPlan(deps Deps, backend string, caps *pyjson.Object, system string) []string {
	deps = deps.Require()
	osKey := OSKey(rawSystem(system, caps))
	if osKey == "windows" && backend == "docker" {
		exe := ""
		if path, err := deps.DesktopPath(); err == nil {
			exe = path
		}
		if !strings.HasSuffix(strings.ToLower(exe), ".exe") || !deps.IsFile(exe) {
			return nil
		}
		return []string{"powershell.exe", "-NoProfile", "-Command", "Start-Process '" + exe + "'"}
	}
	command, found := startCommand[[2]string{osKey, backend}]
	if !found || len(command) == 0 {
		return nil
	}
	if _, ok := deps.LookPath(command[0]); !ok {
		return nil
	}
	out := make([]string, len(command))
	copy(out, command)
	return out
}

// ── 三个步骤 ─────────────────────────────────────────────────────────────────

// LLMStepOptions 是 `llm_step` 的其余入参。
type LLMStepOptions struct {
	Config map[string]any
	// Interactive 交互模式（用户能在终端粘贴 key）。
	Interactive bool
	// Ask 读一行输入（`typer.prompt` 的对位）；nil = 没有可问的通道（走只读那一支）。
	Ask func(prompt string) string
	// Say 进度/提示输出（`console.print` 的对位）；nil = 静默。
	Say    func(message string)
	SetKey func(key string) (string, error)
}

func LLMStep(deps Deps, caps *pyjson.Object, opts LLMStepOptions) StepResult {
	deps = deps.Require()
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	llm := lookup(caps, "llm")
	online := []any{}
	for _, provider := range asList(lookup(llm, "providers")) {
		if !isTable(provider) {
			continue
		}
		if pyStrOr(lookup(provider, "name")) != "ollama" && truthy(lookup(provider, "configured")) {
			online = append(online, provider)
		}
	}
	if len(online) > 0 {
		names := make([]string, 0, len(online))
		for _, provider := range online {
			names = append(names, pyStrOr(lookup(provider, "name"))+"/"+
				pyStrOr(lookup(provider, "model")))
		}
		return StepResult{Key: "llm", Status: "ok", Title: "LLM",
			Detail: "已配置在线 provider：" + strings.Join(names, "、")}
	}

	var base StepResult
	if truthy(lookup(llm, "local_ollama")) {
		base = StepResult{Key: "llm", Status: "warn", Title: "LLM",
			Detail:  "只有本地 Ollama 兜底（效果弱于在线 API）；建议填一个 API key",
			Actions: []string{"config:llm.api_key", "help:" + LLMHelpURL}}
	} else {
		base = StepResult{Key: "llm", Status: "block", Title: "LLM",
			Detail:  "未配置任何可用的 LLM（在线 provider 无 api_key 且本地 Ollama 不可达）",
			Actions: []string{"config:llm.api_key", "use:local-ollama", "help:" + LLMHelpURL}}
	}
	if !opts.Interactive || opts.Ask == nil {
		return base
	}

	say("获取 API key：" + LLMHelpURL + "（也可用其它 OpenAI 兼容端点）")
	// `(ask(...) or "").strip()`：`ask` 回 None / 空串都当"用户跳过"。
	answer := strings.TrimSpace(opts.Ask("粘贴 API key（直接回车跳过，不写入任何文件）: "))
	if answer == "" {
		return base
	}
	writer := opts.SetKey
	if writer == nil {
		writer = deps.SetLLMAPIKey
	}
	path, err := writer(answer)
	if err != nil {
		base.Detail += "（写入配置失败：" + err.Error() + "）"
		return base
	}
	say("已写入 " + path + "（原文件已备份为 .bak）")
	return StepResult{Key: "llm", Status: "ok", Title: "LLM",
		Detail:  "已写入 API key 到 " + path + "（重启引擎/新会话后生效）",
		Applied: true, Changed: true}
}

type Provisioner func(backend string) (ok bool, message string, err error)

// ContainerStepOptions 是 `container_step` 的其余入参。
type ContainerStepOptions struct {
	// Interactive 交互模式（能在终端确认安装 / 自动启动）。
	Interactive bool
	// Ask 读一行输入（`typer.prompt` 的对位）。
	Ask func(prompt string) string
	// Say 进度/提示输出。
	Say        func(message string)
	StepRunner func(argv []string, timeoutSeconds int) error
	// Provisioner 真执行安装命令（只在"用户显式确认 + 不需要提权"之后被调用）；
	// nil = 不代跑（只给可复制的命令）。
	Provisioner Provisioner
	// System 平台覆盖（空串 = 回落到 `caps.host.os`）。
	System string
}

func ContainerStep(deps Deps, caps *pyjson.Object, opts ContainerStepOptions) (StepResult, error) {
	deps = deps.Require()
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	container := lookup(caps, "container")
	backend := pyStrOr(lookup(container, "backend"))
	if backend == "" {
		backend = "none"
	}
	if truthy(lookup(container, "daemon")) {
		extra := ""
		if truthy(lookup(container, "remote")) {
			extra = "｜远程 Docker"
		}
		return StepResult{Key: "container", Status: "ok", Title: "容器后端",
			Detail: backend + " " + pyStrOr(lookup(container, "version")) + "（compose " +
				strOrDash(pyStrOr(lookup(container, "compose"))) + "）" + extra}, nil
	}

	installed := []string{}
	for _, candidate := range asList(lookup(container, "candidates")) {
		if isTable(candidate) && truthy(lookup(candidate, "present")) &&
			pyStrOr(lookup(candidate, "backend")) != "remote" {
			installed = append(installed, pyStrOr(lookup(candidate, "backend")))
		}
	}

	if len(installed) > 0 { // 装了但没跑
		backend = installed[0]
		command := StartPlan(deps, backend, caps, opts.System)
		actions := []string{"start:" + backend, "use:remote-docker", "continue:local-only"}
		detail := backend + " 已安装但守护进程不可达"
		if len(command) > 0 && opts.Interactive && opts.StepRunner != nil {
			say("尝试启动 " + backend + "：" + strings.Join(command, " "))
			if err := opts.StepRunner(command, StartStepTimeout); err == nil {
				return StepResult{Key: "container", Status: "ok", Title: "容器后端",
					Detail:  "已尝试启动 " + backend + "（请稍候重跑 deployfix setup 确认）",
					Applied: true}, nil
			} else {
				detail += "（自动启动失败：" + err.Error() + "）"
			}
		} else if command == nil {
			detail += "（该平台的启动命令需要提权，需你手动执行）"
		}
		return StepResult{Key: "container", Status: "warn", Title: "容器后端",
			Detail: detail, Actions: actions}, nil
	}

	missing := any(nil)
	for _, item := range capabilities.Missing(caps) {
		key := pyStrOr(lookup(item, "key"))
		if key == "container" || key == "container_compose" {
			missing = item
			break
		}
	}
	pick := ""
	for _, action := range asList(lookup(missing, "actions")) {
		text := pyStrOr(action)
		if strings.HasPrefix(text, "install:") && text != "install:vector-extras" {
			pick = strings.SplitN(text, ":", 2)[1]
			break
		}
	}
	if pick == "" {
		pick = "podman"
	}
	plan := ProvisioningPlan(deps, pick, caps, opts.System)
	if plan == nil {
		return StepResult{Key: "container", Status: "warn", Title: "容器后端",
			Detail:  "未检测到容器后端，且当前平台没有可用的安装配方",
			Actions: []string{"use:remote-docker", "continue:local-only"}}, nil
	}

	actions := []string{"install:" + pick, "use:remote-docker", "continue:local-only"}
	detail := "未检测到容器后端：compose/dockerfile/k8s/依赖编排将不可用。" +
		"推荐 " + plan.Title + " —— " + plan.Licensing + "｜安装命令：" + plan.Command
	if !opts.Interactive || opts.Provisioner == nil {
		return StepResult{Key: "container", Status: "warn", Title: "容器后端",
			Detail: detail, Actions: actions}, nil
	}
	if !plan.Available || plan.NeedsElevation {
		say("需要你手动执行：" + plan.Command + "（" + plan.Detail + "）")
		return StepResult{Key: "container", Status: "warn", Title: "容器后端",
			Detail: detail, Actions: actions}, nil
	}

	say("将执行：" + plan.Command)
	answer := ""
	if opts.Ask != nil {
		answer = opts.Ask("确认安装？[y/N] ")
	}
	if !isYes(answer) {
		return StepResult{Key: "container", Status: "warn", Title: "容器后端",
			Detail: detail + "（用户取消安装）", Actions: actions}, nil
	}
	ok, message, err := opts.Provisioner(pick)
	if err != nil {
		return StepResult{}, err
	}
	if ok {
		return StepResult{Key: "container", Status: "ok", Title: "容器后端",
			Detail: "已执行安装：" + plan.Command + "｜" + message, Applied: true}, nil
	}
	return StepResult{Key: "container", Status: "warn", Title: "容器后端",
		Detail:  "安装失败：" + message + "｜可手动执行：" + plan.Command,
		Actions: actions}, nil
}

// SelfcheckStepOptions 是 `selfcheck_step` 的其余入参。
type SelfcheckStepOptions struct {
	// Say 进度输出（同时作为自检引擎的 `progress`）。
	Say    func(message string)
	Fix    bool
	Runner any
}

func SelfcheckStep(deps Deps, config map[string]any, opts SelfcheckStepOptions) StepResult {
	deps = deps.Require()
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	say("正在跑部署前自检（docker / 端口 / 资源 / 工具链 / 文件卫生）…")
	report := deps.RunSelfcheck(config, opts.Fix, say)
	if report == nil {
		report = &selfcheck.Report{}
	}
	counts := report.Counts()
	fixed := report.FixedChecks()
	manual := report.ManualChecks()
	detail := strconv.Itoa(countOf(counts, "ok")) + " 通过 / " +
		strconv.Itoa(countOf(counts, "warn")) + " 警告 / " +
		strconv.Itoa(countOf(counts, "block")) + " 阻断"
	if len(fixed) > 0 {
		detail += "｜已自动修复 " + strconv.Itoa(len(fixed)) + " 项"
	}
	if len(manual) > 0 {
		names := []string{}
		for _, check := range firstChecks(manual, 3) {
			names = append(names, check.Title)
		}
		detail += "｜需人工：" + strings.Join(names, "、")
	}
	status := "ok"
	switch {
	case report.Blocked():
		status = "block"
	case countOf(counts, "warn") > 0:
		status = "warn"
	}
	actions := []string{}
	for _, check := range firstChecks(manual, 3) {
		actions = append(actions, "manual:"+check.Key)
	}
	extra := pyjson.NewObjectFrom(
		pyjson.F("counts", counts),
		pyjson.F("fixed", checkKeys(fixed)),
		pyjson.F("manual", checkKeys(manual)),
	)
	return StepResult{Key: "selfcheck", Status: status, Title: "部署前自检", Detail: detail,
		Actions: actions, Applied: len(fixed) > 0, Extra: extra}
}

// ── 编排 ─────────────────────────────────────────────────────────────────────

// RunSetupOptions 是 `run_setup` 的全部入参。
type RunSetupOptions struct {
	Config      map[string]any
	Interactive bool
	// Say 进度输出。
	Say func(message string)
	Ask func(prompt string) string
	// Runner `container_step` 的 `runner`（`cli/main.py::setup` 传的是 None）。
	Runner func(argv []string, timeoutSeconds int) error
	// Provisioner `container_step` 的 `provisioner`（`cli/main.py` 传 `_setup_provision`）。
	Provisioner Provisioner
	// System 平台覆盖（空串 = 回落到 `caps.host.os`）。
	System string
	// WithSelfcheck 是否跑第 3 步（`--no-selfcheck` 关掉）。
	WithSelfcheck   bool
	BuildCaps       func(config map[string]any) *pyjson.Object
	BackendOverride string
}

func RunSetup(deps Deps, opts RunSetupOptions) (*SetupResult, error) {
	deps = deps.Require()
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	config := opts.Config
	if config == nil {
		loaded, err := deps.LoadConfig()
		if err != nil {
			return nil, err
		}
		config = loaded
	}
	builder := opts.BuildCaps
	if builder == nil {
		builder = deps.BuildCaps
	}
	caps := builder(config)

	result := &SetupResult{ConfigPath: deps.ConfigPath()}
	result.Steps = append(result.Steps, LLMStep(deps, caps, LLMStepOptions{
		Config: config, Interactive: opts.Interactive, Ask: opts.Ask, Say: say}))
	container, err := ContainerStep(deps, caps, ContainerStepOptions{
		Interactive: opts.Interactive, Ask: opts.Ask, Say: say,
		StepRunner: opts.Runner, Provisioner: opts.Provisioner, System: opts.System})
	if err != nil {
		return nil, err
	}
	result.Steps = append(result.Steps, container)
	if opts.WithSelfcheck {
		result.Steps = append(result.Steps, SelfcheckStep(deps, config, SelfcheckStepOptions{
			Say: say, Fix: opts.Interactive}))
	}
	return result, nil
}

type ProvisionRunner func(argv []string) (code int, output string, err error)

// RunProvisionOptions 是 `run_provision` 的其余入参。
type RunProvisionOptions struct {
	Runner  ProvisionRunner
	Timeout int
}

func RunProvision(deps Deps, backend string, command any, opts RunProvisionOptions) (bool, string) {
	deps = deps.Require()
	_ = backend
	argv := commandArgv(command)
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = DefaultProvisionTimeout
	}
	var code int
	var out string
	if opts.Runner != nil {
		var err error
		code, out, err = opts.Runner(argv)
		if err != nil {
			return false, "执行失败：" + err.Error()
		}
	} else {
		result, err := deps.Run(argv, timeout)
		if err != nil {
			return false, "执行失败：" + err.Error()
		}
		if result == nil {
			return false, "执行失败：子进程没有返回结果"
		}
		code, out = result.ReturnCode, result.Stdout+result.Stderr
	}
	tail := []string{}
	for _, line := range pytext.SplitLines(strings.TrimSpace(out)) {
		if strings.TrimSpace(line) != "" {
			tail = append(tail, line)
		}
	}
	if len(tail) > 3 {
		tail = tail[len(tail)-3:]
	}
	joined := strings.Join(tail, "｜")
	if joined == "" {
		joined = "退出码 " + strconv.Itoa(code)
	}
	return code == 0, joined
}

func Provision(deps Deps, config map[string]any, backendKey string, backendOverride string,
	runner ProvisionRunner) (bool, string) {
	deps = deps.Require()
	key := backendOverride
	if key == "" {
		key = backendKey
	}
	caps := deps.BuildCaps(config)
	plan := ProvisioningPlan(deps, key, caps, "")
	if plan == nil {
		return false, "没有 " + backendKey + " 的安装配方"
	}
	return RunProvision(deps, plan.Backend, plan.Command, RunProvisionOptions{Runner: runner})
}

// ── 小工具（Python 语义，别"顺手统一"）───────────────────────────────────────

func rawSystem(system string, caps *pyjson.Object) string {
	if system != "" {
		return system
	}
	return pyStrOr(lookup(lookup(caps, "host"), "os"))
}

// lookup 按键取值（保序对象与普通 map 都认；其余类型当"没有"）。
func lookup(value any, key string) any {
	switch item := value.(type) {
	case *pyjson.Object:
		if item == nil {
			return nil
		}
		out, _ := item.Get(key)
		return out
	case map[string]any:
		return item[key]
	}
	return nil
}

func asMap(value any) map[string]any {
	switch item := value.(type) {
	case map[string]any:
		return item
	case *pyjson.Object:
		if item == nil {
			return map[string]any{}
		}
		out := make(map[string]any, item.Len())
		for _, field := range item.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return map[string]any{}
}

func asList(value any) []any {
	switch item := value.(type) {
	case []any:
		return item
	case []string:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	}
	return nil
}

func isTable(value any) bool {
	switch item := value.(type) {
	case map[string]any:
		return true
	case *pyjson.Object:
		return item != nil
	}
	return false
}

func truthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case int:
		return item != 0
	case int64:
		return item != 0
	case float64:
		return item != 0
	case []any:
		return len(item) > 0
	case []string:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item != nil && item.Len() > 0
	}
	return true
}

func pyStrOr(value any) string {
	if !truthy(value) {
		return ""
	}
	return pyStr(value)
}

func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case *pyjson.Object:
		text, err := pyjson.Serialize(item)
		if err != nil {
			return ""
		}
		return text
	case map[string]any:
		text, err := pyjson.Serialize(item)
		if err != nil {
			return ""
		}
		return text
	case []any:
		text, err := pyjson.Serialize(item)
		if err != nil {
			return ""
		}
		return text
	}
	return pyTextValue(value)
}

// pyTextValue 是标量那一档（`int` / `int64` / `json.Number` / 浮点）。
func pyTextValue(value any) string {
	switch item := value.(type) {
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		// 浮点走共享原语（`pyjson.FormatRepr` = Python `str(float)` / `repr(float)`）。
		return pyjson.FormatRepr(item)
	}
	if text, ok := value.(interface{ String() string }); ok {
		return text.String()
	}
	return ""
}

func firstField(command string) string {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func strOrDash(value string) string {
	if value == "" {
		return "—"
	}
	return value
}

func isYes(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}

func countOf(counts *pyjson.Object, key string) int {
	if counts == nil {
		return 0
	}
	value, _ := counts.Get(key)
	switch item := value.(type) {
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	}
	return 0
}

func firstChecks(checks []selfcheck.Check, limit int) []selfcheck.Check {
	if len(checks) > limit {
		return checks[:limit]
	}
	return checks
}

// checkKeys 取一组结论的 key（`[c.key for c in …]`）。
func checkKeys(checks []selfcheck.Check) []any {
	out := make([]any, 0, len(checks))
	for _, check := range checks {
		out = append(out, check.Key)
	}
	return out
}

func commandArgv(command any) []string {
	switch item := command.(type) {
	case string:
		return strings.Fields(item)
	case []string:
		out := make([]string, len(item))
		copy(out, item)
		return out
	case []any:
		out := make([]string, 0, len(item))
		for _, entry := range item {
			out = append(out, pyStr(entry))
		}
		return out
	}
	return []string{}
}
