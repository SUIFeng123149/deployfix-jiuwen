// Package setupwizard 是**开箱向导**的行为等价迁移（`src/deployfix/setup_wizard.py`，406 行 /
// 11 个公开名）。用户可见后果：`deployfix setup` 三步开箱向导（全新机器从零到能跑）。
//
// # 三条产品纪律（照抄参考实现的模块头，一条都不许"顺手放宽"）
//
//  1. **能只读就只读**：非交互（`--yes` / GUI 首次探测 / `--json`）时**不做任何改动、
//     不装任何东西**，只给结论与可行动作 —— 客户端壳据此渲染按钮；
//  2. **不做静默安装**：真的执行安装必须是"用户显式确认 + 该动作不需要提权（或提权已被允许）"，
//     否则只打印**可直接复制**的命令（ADR-3/§3.1：安装器里不装 Docker，提权+重启会毁掉
//     "免管理员一键"）；
//  3. **依赖探测结论而不是猜**：所有判断都读 `capabilities`（P0 已冻结的契约），
//     本模块**不自己** `which`/`docker info` —— 单一事实来源，客户端与 CLI 结论必然一致。
//     （唯一的例外是"**从能力表的候选里挑一个后端**"这一步：`capabilities.Missing(caps)` 是纯函数，
//     本层直接调它，不重造一份缺口判定。）
//
// # 迁移对照（逐函数）
//
//	ProvisionPlan / StepResult / SetupResult   ← 三个 dataclass（`to_dict` 的**键序是契约**）
//	OSKey                                      ← os_key
//	BackendSpec / BackendRow / BackendTitle / BackendLicensing ← _backend_spec / _backend_row / …
//	ProvisioningPlan                           ← provisioning_plan
//	StartPlan                                  ← start_plan
//	LLMStep                                    ← llm_step
//	ContainerStep                              ← container_step
//	SelfcheckStep                              ← selfcheck_step
//	RunSetup                                   ← run_setup
//	RunProvision                               ← run_provision
//
// # 三处如实登记的差异（金标 regen.py 的文件头也逐条写着）
//
//  1. **死形参/死 helper 照搬不误**：`llm_step(config=…)`、`selfcheck_step(runner=…)`、
//     `run_provision(backend, …)` 三处的形参在参考实现函数体里**一次都没被读**；
//     `_backend_row` 在参考实现里**没有任何调用点**。Go 侧照搬（保留形参并写明"死形参"）
//     并把 `BackendRow` 也冻进金标 —— 它们是这一模块的**既有形状**，不是本轮的改法。
//  2. **注入面形状**：参考实现的 `which` / `probe_env` / `set_key` / `runner` 都是**函数形参带默认值**，
//     Go 没有关键字默认值 ⇒ 落在 `Deps`（`LookPath` / `DesktopPath` / `SetLLMAPIKey` / `Run`）上。
//     `probe_env` 另外收窄成"只抽 `desktop_path`"（参考实现只读这一格）：
//     `DesktopPath func() (string, error)` 回探测到的路径、`IsFile` 单独判"是不是真文件"
//     ⟹ "Windows+docker **只认探测到的真实 exe**、绝不退到别名"这条判据一个字没松。
//  3. **`container_step` 不捕 `provisioner` 的异常**（参考实现里它会直接冒出向导）：
//     Go 没有异常通道 ⇒ `Provisioner` 的第三返回值是 error、`ContainerStep` / `RunSetup`
//     把它**原样冒出**（`RunProvision` 那一支照旧**捕**它，因为参考实现捕）。
//
// # 闸门账（`go-lessons` 第 176 / 193 条：先数原语、再定闸门数）
//
// 本层生产原语**两类**，各挂一道（见 `gates.go`）：
//
//	起子进程（起容器后端 / 真执行安装命令）  DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（**复用家族同名**）
//	写盘（把 API key 写进 config.toml）      DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE（**本层新增**）
//
// **本层没有出网面**（`capabilities` / `llm` / `selfcheck` 各自的出网闸门在它们自己的原语上）
// ⇒ 不新增网络闸门（凭空造一道没有原语可挂的闸门 = 一条假的"已防护"证据）。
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

// ── 常量（参考实现的模块级表）────────────────────────────────────────────────

const (
	// LLMHelpURL 是"去哪拿 API key"那条出路（`LLM_HELP_URL`）。
	LLMHelpURL = "https://platform.deepseek.com/api_keys"
	// DefaultProvisionTimeout 是 `run_provision` 的默认超时秒数（参考实现 `timeout=900`）。
	DefaultProvisionTimeout = 900
	// StartStepTimeout 是"尝试启动容器后端"那条命令的超时秒数（参考实现写死 `runner(command, 60)`）。
	StartStepTimeout = 60
	// NextActionLimit 是 `SetupResult.to_dict()["next"]` 的截断条数（参考实现 `[:6]`）。
	NextActionLimit = 6
)

// pkgManager 复刻 `_PKG_MANAGER`（判定"这条安装命令现在能不能跑"要看包管理器在不在）。
var pkgManager = map[string]string{"windows": "winget", "macos": "brew", "linux": "apt-get"}

// PkgManager 是 `_PKG_MANAGER` 的只读视图。
//
// 导出**只为守卫对账**（`setupwizard_test.go` 里"`manager` 那一支为什么是空转"的不变式）——
// 那份不变式必须拿**这一份表**去算，否则守卫自己就变成"第二份清单"（第一份一漂，
// 守卫要么假绿、要么假红）。
func PkgManager(osKey string) string { return pkgManager[osKey] }

// startCommand 复刻 `_START_CMD`：**启动已装但没跑的守护进程**（不需要提权的那部分）。
//
// 键是 `OSKey` 的取值（windows / macos / linux），**不是** `platform.system()` 的 "darwin"。
// v0.56.42：**Windows + docker 不再走别名**（`Start-Process 'Docker Desktop'`）——
// 本机实测 `Get-Command 'Docker Desktop'` 是 alias-missing，跑它会让 Windows 弹
// 「找不到应用（在 Microsoft Store 中查找应用）」。改成运行时解析真实 exe（见 `StartPlan`）
// ⇒ 那张表里**只有 macOS + docker 一条**，Windows 走 `DesktopPath` + `IsFile`。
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

// ToObject 折成**保序**对象（`ProvisionPlan.to_dict()` 的 8 键**键序是契约**：
// 客户端壳按字段名读，键序进了 `acceptance/50` 与金标）。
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
	// Extra 附加字段（目前只有自检那一步用：`counts` / `fixed` / `manual`）。
	//
	// 用保序对象而不是 `map[string]any`：`counts` 的键序（ok / warn / block）进契约。
	Extra *pyjson.Object
}

// ToObject 折成保序对象（`StepResult.to_dict()`：`extra` **只在非空时出现**）。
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
	Steps []StepResult
	// ConfigPath 是 `config.CONFIG_FILE`（**调用时**由调用方给：Go 侧没有模块级常量）。
	ConfigPath string
}

// Blocked 有没有阻断项（`SetupResult.blocked`，**属性**不是字段）。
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

// ToObject 折成保序对象（`SetupResult.to_dict()`：steps / config_path / blocked / next）。
//
// `next` = 各步 actions **按步序摊平**后的前 6 条（`[a for s in steps for a in s.actions][:6]`）。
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

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
//
// 它是一根**独立于清单的锚**（写死的数，不许写成 reflect 算出来的）：
// `assembly_test.go` 按结构现算一次、`acceptance/50` 再按本函数对一次。
const InjectionPointCount = 12

// Deps 是这一层的全部注入点（生产用 `System()`）。
type Deps struct {
	// IsTTY `sys.stdin.isatty()`（`setup` 命令体判"能不能交互"；`--yes` / `--json` 一律只读）。
	IsTTY func() bool
	// LoadConfig `config.load_config()`（`run_setup(config=None)` 那一支）。
	LoadConfig func() (map[string]any, error)
	// ConfigPath `config.CONFIG_FILE`（`SetupResult.config_path`；**调用时**解析）。
	ConfigPath func() string
	// BuildCaps `capabilities.build_capabilities(config)`（能力表——判据的单一事实来源）。
	BuildCaps func(config map[string]any) *pyjson.Object
	// LookPath `shutil.which`（宿主机类型标识；**当输入**：金标在 Linux 上冻 Windows/macOS 的分支）。
	LookPath func(name string) (string, bool)
	// IsFile `os.path.isfile`（Windows+docker 那一支："探测到的路径是不是真文件"）。
	IsFile func(path string) bool
	// DesktopPath `container_env.probe().desktop_path`（探测失败/探不到 → error）。
	//
	// **刻意比参考实现窄**：参考实现把整个探测对象交给 `start_plan`，但它只读
	// `getattr(env, "desktop_path", "")` 这一格（见包注释第 2 条差异）。
	DesktopPath func() (string, error)
	// SetLLMAPIKey `config.set_llm_api_key(value)`（把用户粘贴的 key 写进配置文件）。
	SetLLMAPIKey func(key string) (string, error)
	// RunSelfcheck `preflight.selfcheck.run_selfcheck(project_root=None, config=…, auto_fix=…,
	// progress=…)` —— 本层不重造自检引擎，只决定"交给它什么"。
	RunSelfcheck func(config map[string]any, autoFix bool, progress func(string)) *selfcheck.Report
	// Run `proc.run_text`（起一个短命子进程并拿到**已解码**的输出）—— `run_provision` 的缺省 runner。
	//
	// 返回的 error 只表示"这个进程起不来 / 超时"；非零退出码不是 error
	// （与 `subprocess.run(check=False)` 同口径，调用方自己看 `ReturnCode`）。
	Run func(argv []string, timeoutSeconds int) (*proc.Result, error)
	// Prompt `typer.prompt` 的对位：把提示写进 `out`、从 stdin 读一行；EOF → 空串。
	//
	// **为什么在向导这一层**：`internal/cli` 一个机器原语都不持有（源码守卫
	// `TestLayerOwnsNoPrimitive` 连 `"os"` 都不许 import）⇒ "读终端"只能是本层的原语。
	Prompt func(prompt string, out io.Writer) string
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string
}

// Require 逐项点名断言注入点都接上了。
//
// 每一格都在**具体函数字段上直接判 `== nil`** —— 不许把值装箱进 `any` 再判
// （Go 里"值为 nil 的函数"装箱后**不等于 nil**，`docs/dev/go-architecture.md` §10.4 第 69 条）。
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

// OSKey 复刻 `os_key`：`caps.host.os` 风格 → toml 子表键（linux / macos / windows）。
//
// **落不到就是 linux**（不是报错）：`darwin` / `mac` / `macos` / `osx` → `macos`、
// `win*` → `windows`、其余（含空串）→ `linux`。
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

// BackendSpec 复刻 `_backend_spec`：从数据表取后端规格（**安装配方也在这里** ——
// 能力表对"选中的后端"不带配方）。
//
// 表来自 `internal/capabilities.LoadBackends()`（`services/container_backends.toml` 的
// `//go:embed` 副本，与 Python 侧逐字节相同，由 `services` 域的金标冻着）。
// 查不到 → **空表**（参考实现 `dict(... or {})`）。
func BackendSpec(backend string) map[string]any {
	spec := capabilities.LoadBackends().Specs[backend]
	if spec == nil {
		return map[string]any{}
	}
	return spec
}

// BackendRow 复刻 `_backend_row`：从 caps 里找到该后端的**检测**信息
// （选中的在 `container` 本身，其余在 `candidates`）。
//
// ⚠ **参考实现里没有任何调用点**（死 helper）；本包照搬并冻进金标 —— 见包注释差异 ①。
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

// BackendTitle 复刻 `_backend_title`（`caps` 形参在参考实现里**没被读**）。
func BackendTitle(caps *pyjson.Object, backend string) string {
	title := pyStrOr(BackendSpec(backend)["title"])
	if title == "" {
		return backend
	}
	return title
}

// BackendLicensing 复刻 `_backend_licensing`（`caps` 形参同样没被读）。
func BackendLicensing(caps *pyjson.Object, backend string) string {
	return pyStrOr(BackendSpec(backend)["licensing"])
}

// ProvisioningPlan 复刻 `provisioning_plan`：生成"装这个容器后端"的计划（**不做任何执行**）。
//
// 判定"现在能不能自动跑"的三条件：① 该平台有对应安装配方；② 配方是**真命令**
// （首 token 能在 PATH 上找到 —— 数据表里 nerdctl 那类"请装 Rancher Desktop"的说明文本
// 不是命令）；③ **不需要提权**（含 `sudo` 的命令一律不代跑 —— 与本项目
// "sudo 被策略禁止"的边界一致）。
//
// `system` 空串 = 参考实现的 `system=None`（回落到 `caps.host.os`）。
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
	// ⚠ 短路口径照抄：首 token 是空串时**不查 PATH**（`bool(binary) and which(binary)`）。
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
		// ⚠ **空转判据**（如实登记，不删代码）：当前数据表下这一支**不可达** ——
		// 12 条 install 命令里非提权的几条首 token 恒等于包管理器名，
		// "首 token 找到、包管理器没找到"不可能同时成立（见包注释差异 ③）。
		// 由 `setupwizard_test.go` 用**注入的假数据表**单独钉。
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

// StartPlan 复刻 `start_plan`："已装但守护进程没跑"时，可用于启动它的命令（不需要提权的才有）。
//
// v0.56.42：Windows 上的 docker 后端**只认探测到的真实 exe** —— 解析不到就回 nil
// （界面显示"手动启动"），**绝不退到别名**：那会弹「找不到应用」把用户带去应用商店。
//
// `system` 空串 = 参考实现的 `system=None`（回落到 `caps.host.os`）。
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
	// Config **死形参**：参考实现的 `config=` 在函数体里一次都没被读（包注释差异 ①）。
	Config map[string]any
	// Interactive 交互模式（用户能在终端粘贴 key）。
	Interactive bool
	// Ask 读一行输入（`typer.prompt` 的对位）；nil = 没有可问的通道（走只读那一支）。
	Ask func(prompt string) string
	// Say 进度/提示输出（`console.print` 的对位）；nil = 静默。
	Say func(message string)
	// SetKey 覆盖"写 key"那一步（`set_key` 形参）；nil → `Deps.SetLLMAPIKey`。
	SetKey func(key string) (string, error)
}

// LLMStep 复刻 `llm_step`：LLM 就绪度 —— 有在线 key → ok；只有本地 Ollama → warn；
// 都没有 → block + 三条出路。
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
		// 向导不该因写配置失败而崩：**只把原因缀在 detail 上**（参考实现同一个形状）。
		base.Detail += "（写入配置失败：" + err.Error() + "）"
		return base
	}
	say("已写入 " + path + "（原文件已备份为 .bak）")
	return StepResult{Key: "llm", Status: "ok", Title: "LLM",
		Detail:  "已写入 API key 到 " + path + "（重启引擎/新会话后生效）",
		Applied: true, Changed: true}
}

// Provisioner 是"真装容器后端"那一步（参考实现的 `provisioner` 形参）。
//
// 第三个返回值 = **参考实现里会从 `provisioner` 冒出的异常** —— `container_step` **不捕**它
// （只捕"尝试启动守护进程"那条 `runner`）。Go 没有异常通道 ⇒ 如实改成 error 冒出，
// `ContainerStep` / `RunSetup` 原样往上传（包注释差异 ③）。
type Provisioner func(backend string) (ok bool, message string, err error)

// ContainerStepOptions 是 `container_step` 的其余入参。
type ContainerStepOptions struct {
	// Interactive 交互模式（能在终端确认安装 / 自动启动）。
	Interactive bool
	// Ask 读一行输入（`typer.prompt` 的对位）。
	Ask func(prompt string) string
	// Say 进度/提示输出。
	Say func(message string)
	// StepRunner 覆盖"尝试启动守护进程"这一步（参考实现的 `runner` 形参，超时写死 60）；
	// nil = **不自动启动**（`cli/main.py::setup` 就是这一档 ⇒ Go 生产装配同样不填）。
	StepRunner func(argv []string, timeoutSeconds int) error
	// Provisioner 真执行安装命令（只在"用户显式确认 + 不需要提权"之后被调用）；
	// nil = 不代跑（只给可复制的命令）。
	Provisioner Provisioner
	// System 平台覆盖（空串 = 回落到 `caps.host.os`）。
	System string
}

// ContainerStep 复刻 `container_step`：容器后端 —— 可用 → ok；已装没起 → 提供启动/远程两条路；
// 完全没装 → 给出可复制的安装命令。
//
// 容器化形态（compose/dockerfile/k8s/依赖编排）在物理上必须有容器后端，
// 所以这一步的结论直接决定"能不能用全部功能"，绝不能含糊其辞。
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

	// 完全没装：从能力表的候选里挑一个（`capabilities` 已按 podman 优先给出推荐）。
	// ⚠ 过滤键里的 `"container_compose"` 是**参考实现的原文**（真实键是 `"compose"`）——
	// 照抄，不许"顺手修正"（那会改变 pick 的来源）。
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
		// ⚠ **空转判据**（如实登记，不删代码）：`missing_capabilities` 给的
		// `install:<pick>` 只可能落在 docker/podman/nerdctl 上，而这三个后端在三个平台上
		// 都有配方 ⇒ 当前数据表下这一支**不可达**（见包注释差异 ③）。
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
		// **不吞**：参考实现这里没有 try/except，异常会冒出整条向导（差异 ③）。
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
	Say func(message string)
	// Fix 能自动修的先修（参考实现默认 True；`run_setup` 传的是 `interactive`）。
	Fix bool
	// Runner **死形参**：参考实现的 `runner=` 在函数体里一次都没被读（包注释差异 ①）。
	Runner any
}

// SelfcheckStep 复刻 `selfcheck_step`：跑一遍部署前自检（**复用**既有 `run_selfcheck`，
// 能自动修的先修）。
//
// `project_root=None` 是**有意**的：开箱向导这一步还没有项目（参考实现写死关键字参数）。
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
	// Config 应用配置（nil → `Deps.LoadConfig()`；参考实现 `config=None` 那一支）。
	Config map[string]any
	// Interactive 交互模式（`interactive=False` 时**纯只读**：不写配置、不装东西、不起进程）。
	Interactive bool
	// Say 进度输出。
	Say func(message string)
	// Ask 读一行输入（只读模式下**不传**）。
	Ask func(prompt string) string
	// Runner `container_step` 的 `runner`（`cli/main.py::setup` 传的是 None）。
	Runner func(argv []string, timeoutSeconds int) error
	// Provisioner `container_step` 的 `provisioner`（`cli/main.py` 传 `_setup_provision`）。
	Provisioner Provisioner
	// System 平台覆盖（空串 = 回落到 `caps.host.os`）。
	System string
	// WithSelfcheck 是否跑第 3 步（`--no-selfcheck` 关掉）。
	WithSelfcheck bool
	// BuildCaps 覆盖能力表构建（参考实现的 `build_caps` 形参）；nil → `Deps.BuildCaps`。
	BuildCaps func(config map[string]any) *pyjson.Object
	// BackendOverride 是**Go 侧新增**的字段（**不是** `run_setup` 的形参）：
	// `cli/main.py::setup` 的 `--backend` 只喂给 `_setup_provision`（`backend_override or backend_key`），
	// 而"拼缺省 provisioner"那一步在生产装配（`cli.System` 的 `SetupRun` 闭包）里做 ——
	// 命令体（`internal/cli`）只管把 flag 传下来。
	BackendOverride string
}

// RunSetup 复刻 `run_setup`：跑向导 —— LLM → 容器后端 → 自检。
//
// `Interactive=false`（或客户端只想探测）时**纯只读**：不写配置、不装东西、不起进程，
// 只返回结论与可行动作 —— 这正是 GUI 壳首启那一屏要的数据。
//
// 返回 error 的两条来源都与参考实现一一对应：
//
//	`Deps.LoadConfig()` 失败  → 参考实现的 `cfg_mod.load_config()` 抛 `ConfigError` 冒出；
//	`Provisioner` 失败        → 参考实现里 `container_step` 不捕 provisioner 的异常（差异 ③）。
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

// ProvisionRunner 覆盖"真执行一条安装命令"那一步（参考实现的 `runner` 形参）。
//
// 第三个返回值 = 参考实现里**被 `run_provision` 捕到**的那类异常（`FileNotFoundError` /
// `TimeoutExpired` / `OSError` 都算），折成 `(false, "执行失败：…")`（**不冒出**）。
type ProvisionRunner func(argv []string) (code int, output string, err error)

// RunProvisionOptions 是 `run_provision` 的其余入参。
type RunProvisionOptions struct {
	// Runner 覆盖真执行（参考实现 `runner=None` → `proc.run_text`）。
	Runner ProvisionRunner
	// Timeout 秒；**0 → `DefaultProvisionTimeout`**（Go 没有关键字默认值，
	// 这里是这个默认值的**唯一来源**）。
	Timeout int
}

// RunProvision 复刻 `run_provision`：真的执行一条安装命令
// （**只应由用户已确认的向导调用**）。
//
// `command` 收 `string`（像参考实现那样按空白切词）或 `[]string` / `[]any`（逐项当 argv）。
// 失败/异常一律折成 `(false, "…")` —— 参考实现**捕**这里的异常（与 provisioner 那一处相反）。
func RunProvision(deps Deps, backend string, command any, opts RunProvisionOptions) (bool, string) {
	deps = deps.Require()
	_ = backend // **死形参**：参考实现的 `backend` 在函数体里一次都没被读（包注释差异 ①）。
	argv := commandArgv(command)
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = DefaultProvisionTimeout
	}
	var code int
	var out string
	if opts.Runner != nil {
		// 参考实现的 `except Exception` 把**注入的 runner** 抛的异常也一并捕住 ⇒
		// Go 侧同样是"error 走进同一条 `执行失败：…`"（不是冒出）。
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

// Provision 复刻 `cli/main.py::_setup_provision`：执行"装容器后端"
// （**仅由向导在用户确认后调用**）。
//
// 它属于**装配层**（参考实现里住在 CLI 那一侧），所以不进 `setupwizard` 金标域：
// 判据由 `internal/cli/setup_test.go` 与真机 `acceptance/50` 钉。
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

// rawSystem 复刻 `system or (caps.get("host") or {}).get("os")`（`or` 的假值语义：
// 空串才回落，`"  "` 是真值 → 走 `OSKey` → `""` → linux）。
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

// asMap 把一个表值折成 `map[string]any`（**顺序不回传**：调用方只按键读）。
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

// asList 复刻"这是个列表吗"（`[]any` / `[]string` 都认；其余 → 空）。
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

// isTable 复刻 `isinstance(x, dict)`。
func isTable(value any) bool {
	switch item := value.(type) {
	case map[string]any:
		return true
	case *pyjson.Object:
		return item != nil
	}
	return false
}

// truthy 复刻 `if x:` 的假值语义（None / False / 0 / "" / 空容器 都是假）。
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

// pyStrOr 复刻 `str(x or "")`（**假值 → 空串**，不是 "None" / "False"）。
func pyStrOr(value any) string {
	if !truthy(value) {
		return ""
	}
	return pyStr(value)
}

// pyStr 复刻不带 `or` 的 `str(x)`（`None` → "None"、`True` → "True"、浮点走 Python repr）。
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

// firstField 复刻 `command.split()[0] if command.split() else ""`（Python 的 `split()`
// 按任意空白切且**去首尾空白**）。
func firstField(command string) string {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// strOrDash 复刻 `x or "—"`（容器那一步的 compose 列）。
func strOrDash(value string) string {
	if value == "" {
		return "—"
	}
	return value
}

// isYes 复刻 `answer.strip().lower() in ("y", "yes")`。
func isYes(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}

// countOf 读 `Report.counts()` 里的一格（缺 → 0，照抄 `counts.get(key, 0)`）。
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

// firstChecks 取前 n 条（参考实现的 `report.manual[:3]`）。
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

// commandArgv 复刻 `command.split() if isinstance(command, str) else list(command)`。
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
