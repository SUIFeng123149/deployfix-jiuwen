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
	ResolvedArgv []string `json:"-"`
	Diff         string
	PlanSteps    []string
	// PlanVerification 是 `submit_plan` 的「怎么验证 / 预期看到什么」（v0.56.108 P1-⑩）。
	//
	// 空串 = 模型没给（旧会话与旧金标全都走这一支，行为逐字节不变）。不设成必填：
	// 计划的第一步本来就常常是"先取证据"，强制填只会让模型编一句废话交差。
	PlanVerification string
}

// RunIO 是**命令输出全文落盘**（审计）的句柄：只回传 tail 给 LLM。
//
// 参考实现的注释（v0.56.48，用户报的「很多工具点详情显示无输出」）就是这一层的契约：
// 文件名的编号必须与**前端拿到的 `tool_index` 同源** —— 前端用的是"第几次工具调用"
// （含 `read_file`/`search` 这类不落盘的），而这里原来是"第几次落盘"（`Counter`）
// → 两个号对不上：编号小的点开看到**别的命令**的输出、编号大的直接 404 → 界面显示"(无输出)"。
// 现在 Agent 每次工具调用前把序号写进 `ToolIndex`，文件名用它；`Counter` 只作兜底。
type RunIO struct {
	SessionDir string
	Counter    int
	ToolIndex  int
}

// NewRunIO 建一个落盘句柄（`RunIO(session_dir=..., tool_index=...)`）。
func NewRunIO(sessionDir string, toolIndex int) *RunIO {
	return &RunIO{SessionDir: sessionDir, ToolIndex: toolIndex}
}

// Paths 只**算出**这次落盘会用到的两个文件名（不写盘、不推进 Counter）。
//
// v0.56.58：给"边跑边落盘"用 —— 命令还在跑的时候就要知道往哪个文件里追加，
// 而编号口径必须与 `Write` **逐字一致**（`ToolIndex` 优先、`Counter+1` 兜底），
// 否则运行期看的和收尾写的会是两个文件。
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

// Write 把一次工具调用的输出落盘，返回 (out, err) 两个路径。
//
// 文件名形状：`<NNN>-<argv[0] 的 "/" 换成 "-">-<kind>.out|.err`
// （`argv` 为空时那一档是字面量 `cmd`）—— **这个形状是契约**（前端按它取回全文）。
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

// pad3 复刻 f"{number:03d}"（负号也算一位，与 Python 一致）。
func pad3(number int) string {
	text := strconv.Itoa(number)
	if len(text) >= 3 {
		return text
	}
	return strings.Repeat("0", 3-len(text)) + text
}

// IndexOf 从落盘文件名里取回编号（`003-cmd-run.out` → 3；取不到 → 0）。
//
// **注意**：这是"从文件名回读"，不是"从计数器算" —— 它正是"编号同源"那条契约的落点，
// 前端拿到的 `log_index` 就是这个数。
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
	Project          models.ProjectProfile
	Env              models.EnvFingerprint
	SessionDir       string
	Config           map[string]any
	Events           EventSink
	Snapshot         Snapshot
	IO               *RunIO
	RequestApproval  func(ApprovalRequest) bool
	RequestBudget    func(map[string]any) string
	TakeBudgetChoice func() string
	ApprovedT1       map[string]bool
	ApprovedFamilies map[string]bool
	LogTailLines     int
	Store            AuditStore
	SessionID        string
	DepsReady        []string
	BgPids           []int
	ResumeInfo       string
	Mission          string
	DeployOptions    map[string]any
	DeployMode       string
	// ToolOutputChars 回传 LLM 的工具输出上限（bringup 降为 4000）。
	ToolOutputChars int
	// CancelEvent 会话取消（Web 停止按钮）；nil = 没挂。
	CancelEvent func() bool
	// ApprovalTimeoutS 审批等待超时（0 = 永不超时）。
	ApprovalTimeoutS float64
	// RootSet 本会话的**根集合**（v0.56.60，第 2 条：前后端分离两仓）——`exec_command` 的 cwd
	// 白名单判据读它。**nil = 单根退化**（只有 `Project.Root`，与加这一层之前逐字一致）；
	// 生产路径由 `NewToolContext` 建好（非 nil），attach 只往里 `Add`。
	RootSet *RootSet
	// RecheckDeployMethod 现读一次磁盘上的部署形态（v0.56.103，P2-⑦ 判据①）。
	//
	// **为什么需要它**：`Project.DeployMethod` 是**接入那一刻**算出来的快照，之后工具体一直
	// 读这一个字段。真机事故（会话 `s9a53d4386f`）里接入时目录还是空的 ⇒ 形态 `unknown`，
	// agent 随后自己写了 `docker-compose.yml` 并起了容器，可 `verify_probe` **仍然**按
	// `unknown` 走 `verify_script` ⇒ 探的是"没有端口目标"⇒ 恒失败；另一头终端摘要却说
	// "已部署成功"。形态在会话里**变了**，工具面不知道。
	//
	// **nil = 不复核**（金标假件 / CLI 装配 / 单元测试都是 nil）⇒ 与加这个字段之前逐字节一致。
	// 生产路径由 `web/run.go` 接上 `intake.Deps.DetectDeployMethod`。
	RecheckDeployMethod func(root string) string
	// SandboxRunner is an optional post-approval execution sink. When set, an
	// approved T2 command is executed here instead of Deps.Runner. It must not
	// weaken approval: ExecCommand calls it only after the existing policy and
	// user-approval path has completed. Legacy runners and golden replays may
	// leave it nil; MCP declares that its sandbox boundary is mandatory.
	SandboxRunner            SandboxRunner
	sandboxExecutionOptional bool
	// ScriptEvidence records the reviewed project deploy.sh outcome for VerifyProbe.
	ScriptEvidence *ScriptEvidence
}

// AllowHostSandboxFallback is reserved for golden replay runners which execute
// pre-recorded commands without touching the host. New product callers do not
// call it, so T3 remains fail-closed when no sandbox sink is installed.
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
	TimeoutSeconds int
}

// SandboxResult reports execution output and whether the command actually ran
// in a sandbox. Callers must never infer Sandboxed from configuration alone.
type SandboxResult struct {
	ExitCode  int
	Stdout    string
	Stderr    string
	Sandboxed bool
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

// NewToolContext 按参考实现的数据类默认值建上下文。
func NewToolContext(project models.ProjectProfile, env models.EnvFingerprint,
	sessionDir string) *ToolContext {
	return &ToolContext{
		Project:          project,
		Env:              env,
		SessionDir:       sessionDir,
		Config:           map[string]any{},
		RequestApproval:  func(ApprovalRequest) bool { return true },
		RequestBudget:    func(map[string]any) string { return "continue" },
		TakeBudgetChoice: func() string { return "" },
		ApprovedT1:       map[string]bool{},
		ApprovedFamilies: map[string]bool{},
		LogTailLines:     30,
		DeployOptions:    map[string]any{},
		DeployMode:       "auto",
		ToolOutputChars:  12000,
		ApprovalTimeoutS: 300.0,
		// 根集合：生产路径**建好非 nil**（单根 = 主根）；attach 只往里加，不换这个字段
		// （换字段就是"读到一半的写"⇒ 数据竞争）。
		RootSet: NewRootSet(project.Root),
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

// ResolveSessionPath 把路径解析到**本会话目录**（只读工具的第二块白名单：会话自己的日志与记录）。
//
// 为什么要开这一格（⑩，v0.56.99，真机 se10b382021）：模型想看自己刚起的那个进程的日志
// （`~/.deployfix/sessions/<id>/logs/bg-cmd-*.tmp`），`read_file` 因为"不在项目根里"直接拒、
// 并说"路径越界或不存在"，而 `logs_fetch` 允许这一格、说的是"日志文件不存在"
// ⇒ **同一个路径、两个工具、两个错因**，模型只好 `cmd /c type` 绕过去 ——
// 白名单没拦住，只是把话说糊涂了。这里把"会话自己的目录"显式开进来，并把两种原因分开说。
//
// 只开**本会话的目录**，不是整个数据目录（别的会话、`deployed.json` 仍旧读不到）。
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

// ResolveProjectPath 把相对路径解析到项目根；越界返回 `("", false)`（只读工具用）。
//
// **注意两处容易写错的地方**（都照参考实现）：
//   - **不检查存在性**（docstring 说"不存在返回 None"，代码只判边界）——
//     "不是文件" 那条错误由调用方的 `IsFile` 给；
//   - `p == root` 也算在项目内（`root in p.parents` 不含自身）。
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
