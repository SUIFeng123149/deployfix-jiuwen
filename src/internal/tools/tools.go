package tools

import (
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
)

// MaxOutput 回传 LLM 的最大字符数（tail 截断；部署托底按 `ctx.ToolOutputChars` 更小）。
const MaxOutput = 6000

// MaxToolOutput 是 `_tail` 的默认上限（`tools/builtin.py` 里那个"半路插进来"的常量）。
const MaxToolOutput = 3000

const (
	ReadFileHeadRatio = 0.25
	TailHeadRatio     = 0.55
	TailTailRatio     = 0.4
	TailMarkerContext = 120
	TailSampleChars   = 200000
	SearchLineChars   = 160
)

var EvidenceRE = regexp.MustCompile(
	`(?im)^.*(?:exception|caused by|traceback|\berror\b|fatal|failed|refused|denied|失败|错误|异常).*$`)

// toolNameRE 是工具名正则（LLM 供应商要求函数名不能带点）。
var toolNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// SearchSkipParts 是 `search` 不进的目录名（`_search` 里的字面量集合）。
var SearchSkipParts = []string{".git", "node_modules", ".venv", "__pycache__", ".eval-session"}

var VerifyWriteMethods = []string{"compose", "dockerfile"}

// ── 闸门 ────────────────────────────────────────────────────────────────────

const (
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	// EnvAllowNetwork 闸门：真发起 HTTP 请求（`http_probe`；本层新增的同类闸门）。
	EnvAllowNetwork = "DEPLOYFIX_TOOLS_ALLOW_NETWORK"
)

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedNetwork 如实回答"出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedError 生产原语在闸门关着时交回的 error（处理器把它翻译成"未执行"）。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// ErrSubprocessGateClosed / ErrNetworkGateClosed 是两个单例（`errors.Is` 判等用）。
var (
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
	ErrNetworkGateClosed    = GateClosedError{Env: EnvAllowNetwork, What: "HTTP 请求"}
)

// ErrRunTimeout 是"子进程超时"的哨兵（对应 `subprocess.TimeoutExpired`）。
var ErrRunTimeout = errors.New("命令超时")

const ExitCodeUnknown = -1

const (
	EndReasonTimeout     = "timeout"
	EndReasonIdle        = "idle"
	EndReasonCancelled   = "cancelled"
	EndReasonStartFailed = "start-failed"
)

var ErrRunIdle = errors.New("命令连续没有输出")

type IdleCutError struct {
	Seconds int
	Output  string
}

func (e IdleCutError) Error() string {
	return "连续 " + strconv.Itoa(e.Seconds) + " 秒没有任何输出"
}

// Is 让 `errors.Is(err, ErrRunIdle)` 成立（调用方只认哨兵，不认具体类型）。
func (e IdleCutError) Is(target error) bool { return target == ErrRunIdle }

var ErrRunCancelled = errors.New("命令被用户中止")

// CancelCutError 是被停止按钮砍掉之后交给上层的错误（与 `IdleCutError` 同构）。
type CancelCutError struct {
	Output string
}

func (e CancelCutError) Error() string { return "命令被用户中止" }

// Is 让 `errors.Is(err, ErrRunCancelled)` 成立。
func (e CancelCutError) Is(target error) bool { return target == ErrRunCancelled }

// ExecutableNotFoundError 对应 Python 的 `FileNotFoundError`（要拿到 `[Errno 2] …` 的文案）。
type ExecutableNotFoundError struct{ Path string }

func (e ExecutableNotFoundError) Error() string {
	return "[Errno 2] No such file or directory: '" + e.Path + "'"
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

// RunResult 是一次子进程的结局（`_run_streaming` 的 `(proc, combined)`）。
type RunResult struct {
	Code     int
	Output   string
	Stderr   string
	DrainCut bool
}

type RunTextFunc func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error)

type RunFunc func(argv []string, cwd string, env map[string]string, timeoutSeconds int,
	onLine func(string)) (*RunResult, error)

type HTTPRequest struct {
	URL            string
	Method         string // "" 或 "GET" = GET；支持 GET/POST/PUT/PATCH/DELETE/HEAD
	Headers        [][2]string
	Body           []byte // 仅方法带 body 时使用（GET/HEAD 忽略）
	TimeoutSeconds float64
	ReadLimit      int
	FollowRedirect bool
}

// HTTPResponse 是一次 HTTP 探测的结局。
type HTTPResponse struct {
	Status  int
	Headers [][2]string
	Body    []byte
}

type HTTPStatusError struct {
	Status  int
	Headers [][2]string
	Body    []byte
}

func (e *HTTPStatusError) Error() string {
	return "HTTPError: HTTP " + strconv.Itoa(e.Status)
}

type PyNetError struct {
	Name string
	Msg  string
}

func (e *PyNetError) Error() string { return e.Name + ": " + e.Msg }

// HTTPFunc 是"发一次 HTTP 请求"的生产原语（闸门挂它的生产实现上）。
type HTTPFunc func(req HTTPRequest) (*HTTPResponse, error)

type BgLauncherFunc func(argv []string, cwd string, env map[string]string,
	logPath string) (int, error)

type DirEntry struct {
	Name  string
	IsDir bool
}

type FS interface {
	Exists(path string) bool
	IsFile(path string) bool
	IsDir(path string) bool
	ReadBytes(path string) ([]byte, error)
	ReadText(path string) (string, error)
	WriteText(path string, text string) error
	MkdirAll(path string) error
	Unlink(path string) error
	Rename(oldPath string, newPath string) error
	AllFiles(root string, pattern string) []string
	ReadDir(path string) ([]DirEntry, error)
}

// AuditStore 是审计落库的接缝（`SessionStore.add_command` / `add_patch`）。
type AuditStore interface {
	AddCommand(sessionID string, argv []string, tier int, approval string, exitCode *int)
	AddPatch(sessionID string, path string, approved bool, diff string)
}

type CommandAudit interface {
	// StartCommand 先落一行（`exit_code` 为 NULL = 还在跑），返回行 id 供结束/撤销时定位。
	StartCommand(sessionID string, argv []string, tier int, approval string) (int64, error)
	FinishCommand(id int64, exitCode *int, endReason string) error
	DiscardCommand(id int64) error
}

// EventSink 是事件总线的接缝（只有 `log_line` 这一种）。
type EventSink interface {
	EmitLogLine(line string)
}

type StateWarner interface {
	EmitStateWarning(message string)
}

type BgRecorder interface {
	Record(pid int, root string, cwd string, argv []string, sessionID string,
		sessionDir string, port int, logPath string, label string)
}

type KBSearcher interface {
	Search(rawError string, topK int) (*kb.SearchResult, error)
	Close()
}

type Deps struct {
	// FS 读/写这台机器（`Path.*` 的读面 + `write_text`/`mkdir`/`unlink` 的写面）。
	FS         FS
	ExpandUser func(path string) string
	Platform   func() string
	Runner     RunFunc
	RunText    RunTextFunc
	BgLauncher BgLauncherFunc
	HTTP       HTTPFunc
	// Env `os.environ`（执行命令时注入的环境基底）。
	Env func() map[string]string
	// Compose `services.compose.resolve_compose(config)`。
	Compose func(config map[string]any) []string
	// Toolchain `toolchain.toolchain_env(config)`（用户级安装 + shim 目录进 PATH）。
	Toolchain func(config map[string]any) map[string]string
	// Now 时钟（后台日志名里的 `int(time.time())`）。
	Now func() int64
	// UUID 后台日志临时名里的 `uuid4().hex[:6]`。
	UUID    func() string
	Events  EventSink
	Pids    BgRecorder
	GateEnv func(string) string
	Verify  VerifyEngine
	// ClusterPlan `k8s_env.cluster_plan`（`env_plan` 的 k8s/helm 分支）。
	ClusterPlan func(config map[string]any) (k8senv.Plan, error)
	// ResolveTool `toolchain.resolve(key, root, config)`（`env_plan` 的 local 分支）。
	ResolveTool   func(key string, root *string, config map[string]any) (*toolchain.Plan, error)
	GetKB         func(config map[string]any) (KBSearcher, error)
	ProjectIssues func(repo string, rawError string, topK int) ([]*kb.Issue, error)
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.FS == nil, "FS")
	add(d.ExpandUser == nil, "ExpandUser")
	add(d.Platform == nil, "Platform")
	add(d.Runner == nil, "Runner")
	add(d.RunText == nil, "RunText")
	add(d.BgLauncher == nil, "BgLauncher")
	add(d.HTTP == nil, "HTTP")
	add(d.Env == nil, "Env")
	add(d.Compose == nil, "Compose")
	add(d.Toolchain == nil, "Toolchain")
	add(d.Now == nil, "Now")
	add(d.UUID == nil, "UUID")
	add(d.GateEnv == nil, "GateEnv")
	add(d.Verify == nil, "Verify")
	add(d.ClusterPlan == nil, "ClusterPlan")
	add(d.ResolveTool == nil, "ResolveTool")
	add(d.GetKB == nil, "GetKB")
	add(d.ProjectIssues == nil, "ProjectIssues")
	if len(missing) > 0 {
		panic("tools: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 FS 会静默读不到文件、缺 Runner 执行类工具一个字节也跑不出去、" +
			"缺 GateEnv 闸门判定失效、缺 Verify 验证类工具会假绿、" +
			"缺 GetKB/ProjectIssues 知识库检索会静默回空 —— 全是假结论）")
	}
	return d
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func Cap(ctx *ToolContext, text string) string {
	limit := MaxOutput
	if ctx != nil && ctx.ToolOutputChars > 0 {
		limit = ctx.ToolOutputChars
	}
	return Tail(text, limit)
}

func Tail(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	sample := runes
	if len(sample) > TailSampleChars {
		sample = sample[:TailSampleChars]
	}
	sampleText := string(sample)
	location := EvidenceRE.FindStringIndex(sampleText)
	if location != nil {
		markerStart := len([]rune(sampleText[:location[0]]))
		start := markerStart - TailMarkerContext
		if start < 0 {
			start = 0
		}
		headLen := int(float64(limit) * TailHeadRatio)
		head := runes[start:min(start+headLen, len(runes))]
		tailLen := int(float64(limit) * TailTailRatio)
		tail := runes[len(runes)-tailLen:]
		if start+len(head) >= len(runes)-tailLen {
			return "[截断 前 " + strconv.Itoa(len(runes)-limit) + " 字符]\n" +
				string(runes[len(runes)-limit:])
		}
		omitted := len(runes) - len(head) - tailLen
		lineNo := 0
		for _, char := range runes[:markerStart] {
			if char == '\n' {
				lineNo++
			}
		}
		lineNo++
		return "[截断：已定位报错标记（第 " + strconv.Itoa(lineNo) + " 行），保留异常处上下文 + 末尾；中间省 " +
			strconv.Itoa(omitted) + " 字符（多为重复栈帧）]\n" +
			string(head) + "\n[... 中间省略 " + strconv.Itoa(omitted) + " 字符 ...]\n" + string(tail)
	}
	headLen := int(float64(limit) * ReadFileHeadRatio)
	tailLen := limit - headLen
	omitted := len(runes) - limit
	return "[截断：保留首尾各一段（中间省 " + strconv.Itoa(omitted) + " 字符）]\n" +
		string(runes[:headLen]) + "\n[... 中间省略 " + strconv.Itoa(omitted) + " 字符 ...]\n" +
		string(runes[len(runes)-tailLen:])
}

var notMigratedTools = map[string]string{}

func NotMigratedTools() []string {
	out := make([]string, 0, len(notMigratedTools))
	for name := range notMigratedTools {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func IsNotMigrated(name string) bool {
	_, ok := notMigratedTools[name]
	return ok
}

// NotMigratedOutput 是"未迁移"回执的正文（点名工具与它缺的那个包，用户可见）。
func NotMigratedOutput(name string) string {
	reason, ok := notMigratedTools[name]
	if !ok {
		return "工具 " + name + " 尚未迁移。"
	}
	return "工具 " + name + " **尚未迁移**：" + reason +
		"。Go 版**没有**替身实现，也不会静默返回成功值 —— 这一步请用 Python 版 `deployfix`。"
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 18 }

func ToolNamePattern() string { return toolNameRE.String() }

// notMigratedHandler 给未迁移的工具生成一个"响亮失败"的处理器。
func notMigratedHandler(name string) HandlerFunc {
	return func(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
		return ToolResult{OK: false, Output: NotMigratedOutput(name)}
	}
}
