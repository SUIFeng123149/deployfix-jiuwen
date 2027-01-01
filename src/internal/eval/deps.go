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
	Approver   Approver
	Store      SessionStore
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
	Tokens     *pyjson.Object
}

type RunResult struct {
	ReturnCode int
	Stdout     string
	Stderr     string
}

type SessionStore interface {
	Commands(sessionID string) ([]*pyjson.Object, error)
	AddCommand(sessionID string, argv any, tier int, approval string, exitCode *int) error
	AddPatch(sessionID string, path string, approved bool, diff string) error
}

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

type Deps struct {
	// FS 假文件系统（读写两面：`exists` / `is_dir` / `iterdir` / `read_text` /
	// `copytree` / `rmtree` / `mkdir`）。
	FS         FS
	Run        func(argv []string, cwd string, timeoutSeconds int) (RunResult, error)
	RunWindows func(argv []string, timeoutSeconds int) (int, error)
	ListenPort func(port int) (PortBinding, error)
	// Now `time.monotonic()`（秒）。
	Now func() float64
	// Sleep `time.sleep(seconds)`。
	Sleep         func(seconds float64)
	NativeWindows func() bool
	// KillPID `winhost.kill_pid(pid, force=…)`（Windows 的回收面）。
	KillPID          func(pid int, force bool) error
	SignalPID        func(pid int, signal int) error
	ListenersWithPID func() ([]ListenerRow, error)
	PrepareProject   func(location string) (*models.ProjectProfile, error)
	CollectEnv       func() *pyjson.Object
	// NewStore `SessionStore(session_dir / "sessions.db")`。
	NewStore func(dbPath string) (SessionStore, error)
	// NewSnapshot `SnapshotManager(session_dir, profile.root)`。
	NewSnapshot func(sessionDir string, projectRoot string) (tools.Snapshot, error)
	// NewRunIO `RunIO(session_dir)`。
	NewRunIO       func(sessionDir string) *tools.RunIO
	NewEvents      func() tools.EventSink
	NewToolContext func(input ToolContextInput) *tools.ToolContext
	NewGateway     func(timeoutSeconds float64) *llm.Gateway
	// BuildRegistry `build_default_registry(include_kb=False)`。
	BuildRegistry func(includeKB bool) *tools.ToolRegistry
	IncludeKB     bool
	RunAgent      func(input AgentInput) (SessionReport, error)
	// ResolveCompose `resolve_compose()`（`compose down --remove-orphans` 的 argv 前半段）。
	ResolveCompose func() []string
	GateEnv        func(name string) string
}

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

func (d Deps) Require() Deps {
	if missing := d.Missing(); len(missing) > 0 {
		panic("eval: 注入点没接上：" + strings.Join(missing, "、") +
			"（`Deps.Require()` 逐项点名；没填的钩子会让评测跑批变成**假判据**）")
	}
	return d
}

func GateEnvOrOS(getenv func(string) string) func(string) string {
	if getenv == nil {
		return OSGateEnv
	}
	return getenv
}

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
