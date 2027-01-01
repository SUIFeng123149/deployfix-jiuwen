package tools

import (
	"strconv"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/models"
)

// ApprovalRequest 是一次审批请求（`tools/ctx.py::ApprovalRequest`）。
type ApprovalRequest struct {
	Kind        string // command | patch | plan | verify
	Tier        int
	Danger      bool
	Description string
	Command     string
	// OriginCommand is the reviewed argv before host path resolution.
	OriginCommand string `json:"-"`
	// OriginArgv preserves the pre-resolution argv boundaries so unattended
	// policy can distinguish shorthand such as sh from a literal path.
	OriginArgv []string `json:"-"`
	// ResolvedArgv keeps array boundaries for the host-resolved command.
	ResolvedArgv     []string `json:"-"`
	Diff             string
	PlanSteps        []string
	PlanVerification string
}

type RunIO struct {
	SessionDir string
	Counter    int
	ToolIndex  int
}

// NewRunIO 建一个落盘句柄（`RunIO(session_dir=..., tool_index=...)`）。
func NewRunIO(sessionDir string, toolIndex int) *RunIO {
	return &RunIO{SessionDir: sessionDir, ToolIndex: toolIndex}
}

func (r *RunIO) Paths(kind string, argv []string) (string, string) {
	number := r.ToolIndex
	if number == 0 {
		number = r.Counter + 1
	}
	return r.pathsFor(number, kind, argv)
}

// pathsFor 是编号已定的那一步（`Write` 传它自增后的 Counter，`Paths` 传推算值）。
func (r *RunIO) pathsFor(number int, kind string, argv []string) (string, string) {
	head := "cmd"
	if len(argv) > 0 {
		head = strings.ReplaceAll(argv[0], "/", "-")
	}
	tag := pad3(number) + "-" + head
	logs := hostpath.Concat(r.SessionDir, "logs")
	return hostpath.Concat(logs, tag+"-"+kind+".out"),
		hostpath.Concat(logs, tag+"-"+kind+".err")
}

func (r *RunIO) Write(deps Deps, kind string, argv []string, code int,
	stdout string, stderr string) (string, string, error) {
	r.Counter++
	number := r.ToolIndex
	if number == 0 {
		number = r.Counter
	}
	out, errPath := r.pathsFor(number, kind, argv)
	logs := hostpath.Concat(r.SessionDir, "logs")
	if err := deps.FS.MkdirAll(logs); err != nil {
		return out, errPath, err
	}
	if err := deps.FS.WriteText(out, stdout); err != nil {
		return out, errPath, err
	}
	if err := deps.FS.WriteText(errPath, stderr); err != nil {
		return out, errPath, err
	}
	return out, errPath, nil
}

func pad3(number int) string {
	text := strconv.Itoa(number)
	if len(text) >= 3 {
		return text
	}
	return strings.Repeat("0", 3-len(text)) + text
}

func IndexOf(path string) int {
	name := hostpath.Name(path)
	head := name
	if index := strings.Index(name, "-"); index >= 0 {
		head = name[:index]
	}
	if head == "" {
		return 0
	}
	for _, char := range head {
		if char < '0' || char > '9' {
			return 0
		}
	}
	value, err := strconv.Atoi(head)
	if err != nil {
		return 0
	}
	return value
}

// ToolContext 是工具执行上下文（项目 / 环境 / 会话目录 / 审批回调 / 事件总线）。
type ToolContext struct {
	Project             models.ProjectProfile
	Env                 models.EnvFingerprint
	SessionDir          string
	Config              map[string]any
	Events              EventSink
	Snapshot            Snapshot
	IO                  *RunIO
	RequestApproval     func(ApprovalRequest) bool
	RequestBudget       func(map[string]any) string
	TakeBudgetChoice    func() string
	ApprovedT1          map[string]bool
	ApprovedFamilies    map[string]bool
	LogTailLines        int
	Store               AuditStore
	SessionID           string
	DepsReady           []string
	BgPids              []int
	SandboxServicePorts map[int]bool
	// DockerServicePorts records ports declared by commands actually routed
	// through the host-docker execution plane.
	DockerServicePorts map[int]bool
	ResumeInfo         string
	Mission            string
	DeployOptions      map[string]any
	DeployMode         string
	// ToolOutputChars 回传 LLM 的工具输出上限（bringup 降为 4000）。
	ToolOutputChars int
	// CancelEvent 会话取消（Web 停止按钮）；nil = 没挂。
	CancelEvent func() bool
	// ApprovalTimeoutS 审批等待超时（0 = 永不超时）。
	ApprovalTimeoutS         float64
	RootSet                  *RootSet
	RecheckDeployMethod      func(root string) string
	SandboxRunner            SandboxRunner
	sandboxExecutionOptional bool
	DockerCommandRunner      func(argv []string, cwd string, env map[string]string, timeout int,
		onLine func(string)) (*RunResult, error)
	DockerBackgroundLauncher func(argv []string, cwd string, env map[string]string,
		logPath string) (int, error)
	// ScriptEvidence records the reviewed project deploy.sh outcome for VerifyProbe.
	ScriptEvidence *ScriptEvidence
	// RedactScriptEvidence marks internal post-repair deployments so they do
	// not overwrite the user's original reviewed script receipt.
	RedactScriptEvidence bool
	// SandboxGateOpen records that the product sandbox gate was enabled for
	// this MCP process. When true, T2 must never fall back to the host.
	SandboxGateOpen bool
	ExcludedPorts   []int
	// OwnedProbe is an optional persistent ownership oracle. It must answer
	// from host registries/listeners, never from model prose.
	OwnedProbe func(port int) (bool, string)
	// ExecutionRecords is host-owned evidence for commands actually executed by
	// the tool layer. It is never inferred from model text or configuration.
	ExecutionRecords []ExecutionRecord
	// RequireOwnedProbe is enabled by product MCP callers. A healthy verdict
	// then needs a project PID/ownership record, not only an open port.
	RequireOwnedProbe bool
	SandboxHTTPProbe  func(port int, path string) (bool, string)
}

// ExecutionRecord is one authoritative execution observation for a session.
type ExecutionRecord struct {
	Tool           string
	OK             bool
	Sandboxed      bool
	ExecutionPlane string
	ExitCode       *int
	Port           int
	PID            int
	URL            string
	HTTPStatus     int
	Detail         string
	Argv           []string
	Root           string
	Cwd            string
}

func (c *ToolContext) AllowHostSandboxFallback(allowed bool) {
	if c != nil {
		c.sandboxExecutionOptional = allowed
	}
}

// ScriptEvidence records the exact reviewed project script outcome.
type ScriptEvidence struct {
	Path       string
	Stdout     string
	ExitCode   int
	NotFound   bool // failed, timed out, or could not be executed
	RecordedAt int64
	Sequence   uint64
}

// SandboxCommand is the minimal command shape handed to a sandbox sink.
type SandboxCommand struct {
	Argv           []string
	Tier           int
	Dir            string
	ProjectRoot    string
	TimeoutSeconds int
	// Background asks the sandbox to start a detached service and return
	// only after its PID is proven alive. It never launches on the host.
	Background bool
}

// SandboxResult reports execution output and whether the command actually ran
// in a sandbox. Callers must never infer Sandboxed from configuration alone.
type SandboxResult struct {
	ExitCode  int
	Stdout    string
	Stderr    string
	Sandboxed bool
	// PID is the detached process id returned by a verified sandbox
	// background launch (zero for ordinary foreground commands).
	PID int
}

// SandboxRunner executes a command after approval. It returns an error when the
// sandbox is unavailable; callers must not fall back to the host runner.
type SandboxRunner interface {
	RunSandbox(command SandboxCommand, onLine func(string)) (SandboxResult, error)
}

// Snapshot 是快照管理器的接缝（`sandbox.SnapshotManager` 的两面：读条目 + 写备份）。
type Snapshot interface {
	Entries() []any
	RecordExecPre(argv []string) any
	BackupFile(path string) (any, error)
}

func NewToolContext(project models.ProjectProfile, env models.EnvFingerprint,
	sessionDir string) *ToolContext {
	return &ToolContext{
		Project:             project,
		Env:                 env,
		SessionDir:          sessionDir,
		Config:              map[string]any{},
		RequestApproval:     func(ApprovalRequest) bool { return true },
		RequestBudget:       func(map[string]any) string { return "continue" },
		TakeBudgetChoice:    func() string { return "" },
		ApprovedT1:          map[string]bool{},
		ApprovedFamilies:    map[string]bool{},
		SandboxServicePorts: map[int]bool{},
		DockerServicePorts:  map[int]bool{},
		LogTailLines:        30,
		DeployOptions:       map[string]any{},
		DeployMode:          "auto",
		ToolOutputChars:     12000,
		ApprovalTimeoutS:    300.0,
		RootSet:             NewRootSet(project.Root),
	}
}

// Cancelled 对应 `ctx.cancelled()`。
func (c *ToolContext) Cancelled() bool {
	return c.CancelEvent != nil && c.CancelEvent()
}

// ApprovedT1Keys 把 `approved_t1` 集合投影成切片（喂 `sandbox.DecideApproval`）。
func (c *ToolContext) ApprovedT1Keys() []string {
	out := make([]string, 0, len(c.ApprovedT1))
	for key := range c.ApprovedT1 {
		out = append(out, key)
	}
	return out
}

// ApprovedFamilyKeys 同上（会话级"同类命令都允许"记忆）。
func (c *ToolContext) ApprovedFamilyKeys() []string {
	out := make([]string, 0, len(c.ApprovedFamilies))
	for key := range c.ApprovedFamilies {
		out = append(out, key)
	}
	return out
}

func ResolveSessionPath(deps Deps, ctx *ToolContext, raw string) (string, bool) {
	if ctx == nil || ctx.SessionDir == "" {
		return "", false
	}
	expanded := deps.ExpandUser(raw)
	target := expanded
	if !hostpath.IsAbs(target) {
		target = hostpath.Concat(ctx.SessionDir, target)
	}
	resolved := hostpath.Resolve(target)
	root := hostpath.Resolve(ctx.SessionDir)
	if hostpath.Equal(resolved, root) || hostpath.ParentsContain(resolved, root) {
		return resolved, true
	}
	return "", false
}

func ResolveProjectPath(deps Deps, ctx *ToolContext, raw string) (string, bool) {
	expanded := deps.ExpandUser(raw)
	target := expanded
	if !hostpath.IsAbs(target) {
		target = hostpath.Concat(ctx.Project.Root, target)
	}
	resolved := hostpath.Resolve(target)
	root := hostpath.Resolve(ctx.Project.Root)
	if hostpath.Equal(resolved, root) || hostpath.ParentsContain(resolved, root) {
		return resolved, true
	}
	return "", false
}
