package agent

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

const (
	EnvAllowNetwork    = llm.EnvAllowNetwork
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	EnvAllowWrite      = "DEPLOYFIX_AGENT_ALLOW_WRITE"
)

func GateNote(env string) string {
	return "未执行（闸门未开：" + env + "=1）"
}

type GatesClosedError struct {
	What string
	Envs []string
}

func (e GatesClosedError) Error() string {
	parts := make([]string, 0, len(e.Envs))
	for _, env := range e.Envs {
		parts = append(parts, env+"=1")
	}
	return e.What + "未执行（闸门未开：" + strings.Join(parts, "、") + "）"
}

func (d Deps) ClosedGates() []string {
	out := []string{}
	if GateClosedNetwork(d.GateEnv) {
		out = append(out, EnvAllowNetwork)
	}
	if GateClosedSubprocess(d.GateEnv) {
		out = append(out, EnvAllowSubprocess)
	}
	if GateClosedWrite(d.GateEnv) {
		out = append(out, EnvAllowWrite)
	}
	return out
}

func (d Deps) requireGates(what string, needs ...string) error {
	closed := d.ClosedGates()
	missing := []string{}
	for _, env := range closed {
		for _, need := range needs {
			if env == need {
				missing = append(missing, env)
			}
		}
	}
	if len(missing) > 0 {
		return GatesClosedError{What: what, Envs: missing}
	}
	return nil
}

// GateClosedNetwork 如实回答"LLM 出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowNetwork) }

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowWrite) }

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程（回滚的 compose down）。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产出网原语真的发了几次 LLM 请求。
func NetworkCalls() int64 { return networkCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（transcript.jsonl 的 open 算一次）。
func WriteCalls() int64 { return writeCalls.Load() }

func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
	writeCalls.Store(0)
}

// AddWriteSentinel 给生产写盘原语用（`ProbeWriteSentinels` 之外唯一 +1 的地方）。
func addSentinel(counter *atomic.Int64) { counter.Add(1) }

type ChatFunc func(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error)

var ErrStreamUnsupported = errors.New("llm: 网关不接受流式参数")

// Registry 是工具注册中心的两面（`ToolRegistry.schemas()` / `.execute(name, args, ctx)`）。
type Registry interface {
	// Schemas 按注册顺序给全部 schema（喂给 LLM 的函数表）。
	Schemas() []any
	Execute(name string, args *pyjson.Object, ctx *Context) tools.ToolResult
}

type Store interface {
	Create(sessionID string, projectRoot string, deployMethod string, payload *pyjson.Object)
	SetState(sessionID string, state string, iteration *int)
	SetSummary(sessionID string, summary string)
	SetTokens(sessionID string, usage *pyjson.Object)
	SetProjectFacts(sessionID string, facts *pyjson.Object)
	Commands(sessionID string) []*pyjson.Object
	Patches(sessionID string) []*pyjson.Object
}

// EmitFunc 是一条事件总线（Agent 自己的 / `ctx.events`）。
type EmitFunc func(kind string, payload *pyjson.Object)

// File 是一次追加写的句柄（`Path.open("a", encoding="utf-8")` 的返回值）。
type File interface {
	// Write `fh.write(text)`。
	Write(text string) error
	Close() error
}

// FS 是这一层"写机器"的原语（写面生产实现挂写闸门 + 落痕哨兵）。
type FS interface {
	// OpenAppend `Path(p).open("a", encoding="utf-8")`。
	OpenAppend(path string) (File, error)
}

type Clock struct {
	// Monotonic `time.monotonic`（transcript 的 `t_ms` 基线）。
	Monotonic func() float64
	// Sleep `time.sleep`（LLM 故障退避）。
	Sleep func(seconds float64)
	// NowUTCISO `time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())`。
	NowUTCISO   func() string
	SleepUnless func(seconds float64, cancelled func() bool) bool
}

type HarvestInput = kb.HarvestInput

type Context struct {
	// ToolContext 传给工具执行（`registry.execute(name, args, ctx)`）。
	ToolContext *tools.ToolContext
	// Project 项目画像。
	Project models.ProjectProfile
	// EnvDict `ctx.env.model_dump()`（保序）。
	EnvDict *pyjson.Object
	// Config `ctx.config`（`[agent]` 段的来源）。
	Config map[string]any
	// Events `ctx.events`（会话创建 / 计划获批两条事件走它）。
	Events EmitFunc
	// SessionDir 会话目录。
	SessionDir string
	// Mission ""=排障 | "bringup"=部署托底。
	Mission string
	// DeployOptions 用户确认的部署要求（保序）。
	DeployOptions *pyjson.Object
	// DeployMode 部署方式偏好：auto|container|local。
	DeployMode string
	// DepsReady 依赖栈就绪描述。
	DepsReady []string
	// ResumeInfo 续诊种子上下文。
	ResumeInfo string
	// SessionID 会话 id（`Run` 开始时注入；供工具审计落库）。
	SessionID string
	// ToolOutputChars 回传 LLM 的工具输出上限。
	ToolOutputChars int
	// RequestApproval 审批应答器（计划审批；命令审批在工具层）。
	RequestApproval func(tools.ApprovalRequest) bool
	AskUser         func(question string, options []string) (string, bool)
	RequestBudget   func(info *pyjson.Object) string
	// TakeBudgetChoice 取用户"迟到"的预算选择（不阻塞）。
	TakeBudgetChoice func() string
	// Cancelled 会话是否被用户取消。
	Cancelled func() bool
	// IO 命令输出落盘句柄（可为 nil）。
	IO               *tools.RunIO
	Components       []any
	SiblingRepos     []any
	RequiredServices []any
	ServiceUnits     []any
	ExtraMessages    func() []string
}

func (c *Context) envObject() *pyjson.Object {
	if c.EnvDict == nil {
		return pyjson.NewObject()
	}
	return c.EnvDict
}

func (c *Context) toolContext() *tools.ToolContext {
	if c.ToolContext == nil {
		return &tools.ToolContext{}
	}
	return c.ToolContext
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

type Deps struct {
	Chat    ChatFunc
	Verdict ChatFunc
	UUID    func() string
	// Registry 工具注册中心（schemas + execute）。
	Registry Registry
	// Store 会话落库。
	Store Store
	// Emit Agent 自己的事件总线（状态变化 / 用量 / 护栏警告 / 里程碑…）。
	Emit EmitFunc
	// EmitCtx `ctx.events`（会话创建 / 计划获批）。
	EmitCtx EmitFunc
	// Clock 时钟三件事。
	Clock *Clock
	// FS 写盘原语（`transcript.jsonl`；生产实现挂写闸门 + 落痕哨兵）。
	FS           FS
	ComposeHint  func() string
	RefreshFacts func(project models.ProjectProfile) (models.ProjectProfile, *pyjson.Object, error)
	HarvestCase  func(HarvestInput) (*pyjson.Object, error)
	HarvestIndex func(caseObj *pyjson.Object) error
	// FindCompose `intake.deploy_detect.find_compose(root)`（回滚用）。
	FindCompose func(projectRoot string) *string
	// ResolveCompose `services.compose.resolve_compose()`（回滚用）。
	ResolveCompose func() []string
	// WithFile `services.compose.with_file(base, compose_file)`（回滚用；`nil` = 没有 -f）。
	WithFile      func(base []string, composeFile *string) []string
	RunSubprocess func(argv []string, cwd string, timeoutSeconds int) (int, string)
	// ReadText `Path(p).read_text(encoding="utf-8")`（回滚读 `bg_pids.json`）。
	ReadText func(path string) (string, error)
	GateEnv  func(string) string
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Chat == nil, "Chat")
	add(d.Verdict == nil, "Verdict")
	add(d.UUID == nil, "UUID")
	add(d.Registry == nil, "Registry")
	add(d.Store == nil, "Store")
	add(d.Emit == nil, "Emit")
	add(d.EmitCtx == nil, "EmitCtx")
	add(d.Clock == nil, "Clock")
	add(d.FS == nil, "FS")
	add(d.ComposeHint == nil, "ComposeHint")
	add(d.RefreshFacts == nil, "RefreshFacts")
	add(d.HarvestCase == nil, "HarvestCase")
	add(d.HarvestIndex == nil, "HarvestIndex")
	add(d.FindCompose == nil, "FindCompose")
	add(d.ResolveCompose == nil, "ResolveCompose")
	add(d.WithFile == nil, "WithFile")
	add(d.RunSubprocess == nil, "RunSubprocess")
	add(d.ReadText == nil, "ReadText")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("agent: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Chat 会话一步都走不了、缺 Registry 工具调用静默变成空结果、" +
			"缺 Store 状态与结论不落库、缺 Clock 假时钟失效、缺 FS 轨迹丢失、" +
			"缺 GateEnv 闸门判定失效 —— 全是假结论）")
	}
	return d
}

func InjectionPointCount() int { return 19 }

// ── 小工具 ──────────────────────────────────────────────────────────────────

// isGateClosed 认出"闸门关着"这一类错误。
func isGateClosed(err error) bool {
	if err == nil {
		return false
	}
	var typed GatesClosedError
	return errors.As(err, &typed)
}

func pyIntOr(value any, fallback int) int {
	if isFalsy(value) {
		return fallback
	}
	switch typed := value.(type) {
	case string:
		if text, ok := parseIntLiteral(typed); ok {
			return text
		}
		return fallback
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	}
	if text, ok := parseIntLiteral(pyStr(value)); ok {
		return text
	}
	return fallback
}

func isFalsy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case bool:
		return !typed
	case string:
		return typed == ""
	case int:
		return typed == 0
	case int64:
		return typed == 0
	case float64:
		return typed == 0
	case []any:
		return len(typed) == 0
	case *pyjson.Object:
		return typed == nil || typed.Len() == 0
	case map[string]any:
		return len(typed) == 0
	}
	if number, ok := numberText(value); ok {
		return number == "0" || number == "0.0"
	}
	return false
}

func numberText(value any) (string, bool) {
	if text, ok := value.(interface{ String() string }); ok {
		switch value.(type) {
		case *pyjson.Object:
			return "", false
		}
		return text.String(), true
	}
	return "", false
}

func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return typed
	case float64:
		return pyjson.FormatFloat(typed)
	case int:
		return itoa(typed)
	case int64:
		return itoa(int(typed))
	}
	if number, ok := numberText(value); ok {
		return number
	}
	return fmt.Sprintf("%v", value)
}

func parseIntLiteral(text string) (int, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, false
	}
	negative := false
	if trimmed[0] == '+' || trimmed[0] == '-' {
		negative = trimmed[0] == '-'
		trimmed = trimmed[1:]
	}
	if trimmed == "" {
		return 0, false
	}
	value := 0
	for _, char := range trimmed {
		if char < '0' || char > '9' {
			return 0, false
		}
		value = value*10 + int(char-'0')
	}
	if negative {
		value = -value
	}
	return value, true
}

// itoa 是 `str(int)`（负号也算一位）。
func itoa(value int) string {
	return fmt.Sprintf("%d", value)
}
