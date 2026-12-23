package eval

import (
	"sort"
	"strings"

	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
//
// 它是一根**独立于清单的锚**（写死的数，不许写成 reflect 算出来的）：
// `assembly_test.go` 按结构现算一次、`acceptance/56` 再按本函数对一次。
func InjectionPointCount() int { return injectionPointCount }

const injectionPointCount = 22

// ToolContextInput 是建 `tools.ToolContext` 需要的那些格（本层不重造上下文，只决定交给它什么）。
type ToolContextInput struct {
	Project    *models.ProjectProfile
	Env        *pyjson.Object
	SessionDir string
	Config     map[string]any
	Events     tools.EventSink
	Snapshot   tools.Snapshot
	IO         *tools.RunIO
	// Approver 就是 `request_approval` —— 评测口径是 `EvalApproverFn`（**拒绝一切 T3**）。
	Approver Approver
	Store    SessionStore
}

// AgentInput 是"跑一条会话"需要的全部输入（`Agent(...).run()` 那一层）。
type AgentInput struct {
	Gateway     *llm.Gateway
	Registry    *tools.ToolRegistry
	ToolContext *tools.ToolContext
	Store       SessionStore
	Events      tools.EventSink
	Project     models.ProjectProfile
	Env         *pyjson.Object
	Config      map[string]any
	SessionDir  string
	Approver    Approver
}

// SessionReport 是 `Agent(...).run()` 交回的那几格（`report.final_state` 等）。
type SessionReport struct {
	SessionID  string
	FinalState string
	Iterations int
	ToolCalls  []string
	Summary    string
	// Tokens 本次会话的 LLM 用量（`report.usage` 的原样快照；nil = 没有用量信息）。
	//
	// v0.56.176 新增：评测结果以前**不报 token**，要算一个班的成本只能自己去
	// `<workdir>/.eval-session/sessions.db` 里扒 `sessions.tokens`（`store.SetTokens` 写的
	// 就是这一格）。教学场景里成本是硬约束，所以把它提到结果对象上。
	Tokens *pyjson.Object
}

// RunResult 复刻 `subprocess.run(...)` 的结果面（本层只用 rc / stdout / stderr）。
type RunResult struct {
	ReturnCode int
	Stdout     string
	Stderr     string
}

// SessionStore 是 `SessionStore(session_dir / "sessions.db")` 的接缝。
//
// 三个方法都是**参考实现那一层要的**：`Commands` 是判分口径读的（`store.commands(session_id)`），
// `AddCommand` / `AddPatch` 是 `ToolContext` 的审计面（逐命令审计），签名与 `*store.Store`
// **逐字相同** —— 生产装配不需要任何转换（`var _ SessionStore = (*store.Store)(nil)`）。
type SessionStore interface {
	Commands(sessionID string) ([]*pyjson.Object, error)
	AddCommand(sessionID string, argv any, tier int, approval string, exitCode *int) error
	AddPatch(sessionID string, path string, approved bool, diff string) error
}

// ListenerRow 是 `winhost.listeners_with_pid()` 的一行。
//
// 两个字段刻意是 `any`：参考实现拿到的是**字典**（`row["port"]` / `row["pid"]`），
// 成员判定与 `> 0` 比较都按鸭子类型走 —— pid 不是数字时是**响亮报错**
// （金标 `killports_win_bad_pid` 冻着这一支）。生产装配填的是 `winhost.NetstatRow` 的 int 字段。
type ListenerRow struct {
	Port any
	PID  any
}

// PortBinding 是"一个被占住的本机端口"的接缝（关掉它 = `socket.close()`）。
type PortBinding interface {
	Close() error
}

// Approver 是评测审批策略的签名（`request_approval`）。
type Approver func(tier int) bool

// Deps 是这一层的全部注入点（生产用 `System()`）。
//
// **每一格都是"读机器 / 写机器 / 起子进程 / 占端口 / 读时钟"**；`golden_test.go` 的假件面
// 与 `regen.py` 的注入面**一一对应**（`calls` 的顺序与实参逐字冻着）。
type Deps struct {
	// FS 假文件系统（读写两面：`exists` / `is_dir` / `iterdir` / `read_text` /
	// `copytree` / `rmtree` / `mkdir`）。
	FS FS
	// Run `subprocess.run`（docker / docker compose / pkill / fuser / sleep）——**子进程闸门**。
	//
	// `timeoutSeconds == 0` = 不设超时（参考实现的 `timeout` 缺省是 `None`）；
	// 非零退出码**不是** error（与 `check=False` 同口径，调用方自己看 `ReturnCode`）。
	Run func(argv []string, cwd string, timeoutSeconds int) (RunResult, error)
	// RunWindows `winhost.run_windows`（Windows 上的 `taskkill`）——**子进程闸门**。
	RunWindows func(argv []string, timeoutSeconds int) (int, error)
	// ListenPort 真占一个本机端口（`setsockopt(SO_REUSEADDR)` → `bind(("0.0.0.0", port))` →
	// `listen(1)`）——**占端口闸门**。
	ListenPort func(port int) (PortBinding, error)
	// Now `time.monotonic()`（秒）。
	Now func() float64
	// Sleep `time.sleep(seconds)`。
	Sleep func(seconds float64)
	// NativeWindows `winhost.native_windows()`（**逐 pid** 判，别缓存）。
	NativeWindows func() bool
	// KillPID `winhost.kill_pid(pid, force=…)`（Windows 的回收面）。
	KillPID func(pid int, force bool) error
	// SignalPID `os.kill(pid, sig)`（POSIX 的回收面；`SIGTERM` = 15）。
	//
	// **没有杀进程闸门**：本仓库四处会杀进程的层（`internal/gc` / `internal/procs` /
	// `internal/deployed`）都把它当**注入点**而不是闸门 —— 这里是同一口径。
	SignalPID func(pid int, signal int) error
	// ListenersWithPID `winhost.listeners_with_pid()`（`netstat -ano` 的 LISTENING 行）。
	//
	// 它**回 error**（而不是"没有行"）：闸门关着时那是"这一步没做"，
	// 不能悄悄退化成"没有监听进程要回收"（那是假形状）。
	ListenersWithPID func() ([]ListenerRow, error)
	// PrepareProject `prepare_project(location)` —— 本层不重造接入层。
	PrepareProject func(location string) (*models.ProjectProfile, error)
	// CollectEnv `collect_env()`（**原始 dict**：它一路进 `ToolContext` 与假件面，
	// 生产装配用 `envfingerprint.CollectEnv(...).ToDict()`）。
	CollectEnv func() *pyjson.Object
	// NewStore `SessionStore(session_dir / "sessions.db")`。
	NewStore func(dbPath string) (SessionStore, error)
	// NewSnapshot `SnapshotManager(session_dir, profile.root)`。
	NewSnapshot func(sessionDir string, projectRoot string) (tools.Snapshot, error)
	// NewRunIO `RunIO(session_dir)`。
	NewRunIO func(sessionDir string) *tools.RunIO
	// NewEvents `EventBus()`（参考实现建了**两条**：一条给上下文、一条给 Agent）。
	NewEvents func() tools.EventSink
	// NewToolContext 把上面那几格折成 `ToolContext(...)`（**本层不重造上下文**）。
	NewToolContext func(input ToolContextInput) *tools.ToolContext
	// NewGateway `LLMGateway(timeout=…)` —— 本层不重造网关（出网闸门在网关自己那一层）。
	NewGateway func(timeoutSeconds float64) *llm.Gateway
	// BuildRegistry `build_default_registry(include_kb=False)`。
	BuildRegistry func(includeKB bool) *tools.ToolRegistry
	// IncludeKB 把 `kb_search` 放回工具集（`EnvWithKB` / `SystemOptions.IncludeKB` 那一档）。
	//
	// **缺省 false = 参考实现语义**（评测写死 `include_kb=False`：可复现、不依赖 embedding 模型）；
	// 置 true ⇒ `RunScenario` 会 `BuildRegistry(true)`，从而**把检索层纳入评测**。
	// 它不是注入点（bool 不进 `Missing()`），所以老调用方零改动。
	IncludeKB bool
	// RunAgent `Agent(gateway, registry, ctx, store, EventBus()).run()` —— 整条会话链。
	//
	// **本层不重造 Agent 装配**（那是 `internal/agent` + 会话上下文的活）：生产装配由
	// **调用方注入**（`SystemOptions.RunAgent`）；没注入时给一个**响亮**的"未装配"错误
	// （`ErrRunAgentNotWired`），**绝不**回一个"跑过了、没发现问题"的假成功
	// （`go-lessons` 第 75 条 / 第 209 条）。
	RunAgent func(input AgentInput) (SessionReport, error)
	// ResolveCompose `resolve_compose()`（`compose down --remove-orphans` 的 argv 前半段）。
	ResolveCompose func() []string
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(name string) string
}

// Missing 逐项点名没接上的注入点（**排序**后返回；`nil` = 全接上了）。
//
// 每一格都在**具体函数字段上直接判 `== nil`** —— 不许把值装箱进 `any` 再判
// （Go 里"值为 nil 的函数"装箱后**不等于 nil**，`docs/dev/go-architecture.md` §10.4 第 69 条；
// `internal/assemblyguard` 的 R2 守卫专门掐死那种写法）。
func (d Deps) Missing() []string {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.FS == nil, "FS")
	add(d.Run == nil, "Run")
	add(d.RunWindows == nil, "RunWindows")
	add(d.ListenPort == nil, "ListenPort")
	add(d.Now == nil, "Now")
	add(d.Sleep == nil, "Sleep")
	add(d.NativeWindows == nil, "NativeWindows")
	add(d.KillPID == nil, "KillPID")
	add(d.SignalPID == nil, "SignalPID")
	add(d.ListenersWithPID == nil, "ListenersWithPID")
	add(d.PrepareProject == nil, "PrepareProject")
	add(d.CollectEnv == nil, "CollectEnv")
	add(d.NewStore == nil, "NewStore")
	add(d.NewSnapshot == nil, "NewSnapshot")
	add(d.NewRunIO == nil, "NewRunIO")
	add(d.NewEvents == nil, "NewEvents")
	add(d.NewToolContext == nil, "NewToolContext")
	add(d.NewGateway == nil, "NewGateway")
	add(d.BuildRegistry == nil, "BuildRegistry")
	add(d.RunAgent == nil, "RunAgent")
	add(d.ResolveCompose == nil, "ResolveCompose")
	add(d.GateEnv == nil, "GateEnv")
	sort.Strings(missing)
	return missing
}

// Require 逐项点名断言注入点都接上了（缺一个当场 panic 点名）。
func (d Deps) Require() Deps {
	if missing := d.Missing(); len(missing) > 0 {
		panic("eval: 注入点没接上：" + strings.Join(missing, "、") +
			"（`Deps.Require()` 逐项点名；没填的钩子会让评测跑批变成**假判据**）")
	}
	return d
}

// GateEnvOrOS 返回读闸门环境的函数（`nil` → `os.Getenv`）。
func GateEnvOrOS(getenv func(string) string) func(string) string {
	if getenv == nil {
		return OSGateEnv
	}
	return getenv
}

// envFingerprintOf 把 `collect_env()` 的原始 dict 折回模型（**复用模型自己的解析器**，
// 不在这里另写一份字段映射 —— `internal/web` 有一份未导出的同族助手，本包不重复它）。
func envFingerprintOf(raw *pyjson.Object) models.EnvFingerprint {
	if raw == nil {
		return models.NewEnvFingerprint()
	}
	parsed, err := models.ParseEnvFingerprint([]byte(pyjson.CanonicalString(raw)))
	if err != nil {
		return models.NewEnvFingerprint()
	}
	return parsed
}

// _ 保证接口在编译期被检查：生产 `*store.Store` 必须满足 `CommandStore`。
var _ = envfingerprint.CollectEnv
