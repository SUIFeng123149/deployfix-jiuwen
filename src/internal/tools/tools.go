// Package tools 是**工具层**（参考实现 `tools/{ctx,registry,builtin}.py`，1,273 行）：
// Agent 真正干活的那一层 —— 14 个内置工具 + 证据优先截断 + `log_index` 同源编号。
//
// Go 侧对位的文件：`tools.go`（常量 / 错误 / 注入面 `Deps`）/ `ctx.go`（上下文 + `RunIO`）/
// `registry.go`（注册中心）/ `diff.go`（`difflib.unified_diff` 的逐字复刻）/
// `builtin.go`（只读工具）/ `exec.go`（执行类工具 + `fs_patch`）/ `extras.go`
// （`known_issue_lookup` + `http_probe`）/ `defaults.go`（14 个工具的 schema）/
// `system.go`（生产装配 + 闸门 + 落痕哨兵）。
//
// # 四类判据（金标域 `testdata/golden/tools`）
//
//  1. **给 LLM 的契约**：14 个工具的名字 / 描述 / 参数 JSON Schema / 注册顺序
//     （`prompt.md` §3.5 —— **名字逐字不许改**）；
//  2. **输出证据优先截断**（`Tail` / `Cap`）：命中报错标记时保留"标记处上下文 + 末尾"
//     并**显式标注省略字符数**；
//  3. **`log_index` 同源编号**（`RunIO`）：编号取**工具调用序号**，`_counter` 只作兜底；
//  4. **执行类工具的全部前置判定**：命令形态归一化、shell 操作符拒绝、畸形路径拒绝、
//     `cwd` 严格限定项目根内（**在审批之前**校验）、T0–T3 分级与审批、`sudo` 直接拒、
//     超时钳位、注入的环境、后台启动、审计落库、`suspect_success`。
//
// # 安全（用户明令：`prompt.md` §10 DoD "危险命令真值表与 Python 版一致"）
//
// 执行类工具**必须**走已迁的 `internal/sandbox` 策略判定 ——
// `ExecCommand` 用 `sandbox.AnalyzeCommand` 分级、`sandbox.DecideApproval` 定审批，
// 参考实现怎么串就怎么串，**一个 T 级都没放宽**（`T3 永不自动放行` 另有独立单测）。
//
// # 闸门（默认全关）
//
// 两道，都**挂在生产原语上**（docs §10.4 第 108 条），不是挂在业务分支上：
//
//	子进程  DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（常量名与 intake / compose / reuse /
//	        envfingerprint / sandbox **逐字节相同**）
//	出网    DEPLOYFIX_TOOLS_ALLOW_NETWORK（本层新增的同类闸门，只有 http_probe 用）
//
// 关着时：`ExecCommand` / `LogsFetch` 如实"命令未执行（闸门未开）"、`HTTPProbe` 如实
// "未发起请求（闸门未开）" —— **不返回**参考实现里"执行了但失败"那个形状
// （那会让用户以为机器上真的试过了）。落痕哨兵 `ExternalCalls()` / `NetworkCalls()` 恒 0。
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

// ReadFileHeadRatio / TailHeadRatio / TailTailRatio / TailMarkerContext 是截断比例
// （**它们本身是契约**：改一个数字，用户看到的省略字符数就变了）。
const (
	ReadFileHeadRatio = 0.25
	TailHeadRatio     = 0.55
	TailTailRatio     = 0.4
	TailMarkerContext = 120
	TailSampleChars   = 200000
	SearchLineChars   = 160
)

// EvidenceRE 是"报错标记"正则（`_EVIDENCE_RE`，**逐字照抄**）。
//
// **登记在案**：`\b` 只认 ASCII（Python 是 Unicode 语义，同 intake / sandbox 那两批）。
var EvidenceRE = regexp.MustCompile(
	`(?im)^.*(?:exception|caused by|traceback|\berror\b|fatal|failed|refused|denied|失败|错误|异常).*$`)

// toolNameRE 是工具名正则（LLM 供应商要求函数名不能带点）。
var toolNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// SearchSkipParts 是 `search` 不进的目录名（`_search` 里的字面量集合）。
var SearchSkipParts = []string{".git", "node_modules", ".venv", "__pycache__", ".eval-session"}

// VerifyWriteMethods 是"验证里的写动作"（compose up / docker build+run）—— T1 审批。
var VerifyWriteMethods = []string{"compose", "dockerfile"}

// ── 闸门 ────────────────────────────────────────────────────────────────────

const (
	// EnvAllowSubprocess 闸门：真起子进程（与 intake / compose / reuse / envfingerprint /
	// sandbox 的五处常量**逐字节相同**，装配守卫里有相等断言）。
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

// ExitCodeUnknown 是「命令结束了，但拿不到退出码」的记账值（v0.56.167）。
//
// **为什么不用 NULL**：`exit_code IS NULL` 在 `deployed/lifecycle.go` 里的意思是
// 「会话结束时它还在跑」。超时 / 空闲切断 / 用户中止 / 起不来这四条路径写 NULL，会让已经
// 死掉的命令一直被 `SessionOpenCommands` 当成常驻服务 —— 点一下「启动」就把它们再拉一遍。
//
// **为什么是 -1**：Go 的 `ProcessState.ExitCode()` 对"没有退出状态"（被信号杀死、根本没起来）
// 本来就回 -1，这四条路径要么是我们亲手杀掉的、要么进程压根没起来，正是同一种"没有退出状态"。
// 想区分是哪一种看工具输出里那句话；账本只负责记「结束了、没拿到码」。
const ExitCodeUnknown = -1

// 命令结束原因（`commands.end_reason`，v0.56.171）。
//
// 只有「结束了、但没拿到退出码」那四条路径会写；正常结束写空串（NULL）。写 `end_reason` 之后
// `exit_code` 仍然是 NULL —— 于是 `exit_code IS NULL` 重新只剩一个意思：这条命令**现在还在跑**。
//
// 值刻意用英文短串：这一列会进库、会被 SQL 过滤（`OpenCommands`），将来还可能进报告；
// 中文留给渲染层，账本只存稳定的机器可读值。
const (
	EndReasonTimeout     = "timeout"
	EndReasonIdle        = "idle"
	EndReasonCancelled   = "cancelled"
	EndReasonStartFailed = "start-failed"
)

// ErrRunIdle 是"命令连续没有输出、被空闲看门狗砍掉"的哨兵（对应 `proc.ErrIdle`，v0.56.161）。
//
// 与 `ErrRunTimeout` 分开的理由和 proc 层一致：「你给的时限到了」和「它一声不响像卡住」该说的话
// 不同 —— 前者该调 `timeout_s`，后者该 `background=true` 或让命令有输出。混成一句，模型只会去
// 调时限，而真正的问题是它根本不该在前台等。
var ErrRunIdle = errors.New("命令连续没有输出")

// IdleCutError 是空闲看门狗砍掉命令之后交给上层的错误。
//
// 为什么不只用哨兵：`proc.RunStreaming` 被砍时**照样返回部分结果**（"卡住之前吐了什么"是判断
// 卡在哪里的第一手证据），而 `RunFunc` 的错误返回足够把这段文本一起带上来 —— 丢掉它，模型就只剩
// 「没输出」三个字，得从头再跑一遍才知道卡在哪。
type IdleCutError struct {
	Seconds int
	Output  string
}

func (e IdleCutError) Error() string {
	return "连续 " + strconv.Itoa(e.Seconds) + " 秒没有任何输出"
}

// Is 让 `errors.Is(err, ErrRunIdle)` 成立（调用方只认哨兵，不认具体类型）。
func (e IdleCutError) Is(target error) bool { return target == ErrRunIdle }

// ErrRunCancelled 是"命令被用户按下停止"的哨兵（对应 `proc.ErrCancelled`，v0.56.163）。
//
// 第三种死法，得说第三种话：超时该调 `timeout_s`、空闲该 `background=true`，而取消之后会话
// 已经停了 —— 该说的是「这次是被人叫停的，接着做请新建会话或 resume」，不是去调参数。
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
	Code   int
	Output string
	Stderr string
	// DrainCut 表示收尾时没等到管道 EOF（子进程退了，但有别的进程还攥着它的输出写端）。
	//
	// ⚠ 它不是失败：`Code` 与 `Output` 都是真的，只是**尾部可能没收到**。工具层据此
	// 加一句说明，别让用户以为"命令没跑起来"（2026-10-24 六仓库实测，`cmd /c start` 那次）。
	DrainCut bool
}

// RunTextFunc 是"跑一条命令、一次性拿到合并输出"的原语（对应 `proc.run_text`）——
// `logs_fetch` 的 docker / systemd 两条分支用它。**闸门同样挂在生产实现上**。
type RunTextFunc func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error)

// RunFunc 是"起一次子进程并合并输出"的生产原语（对应 `subprocess.Popen(... stdout=PIPE,
// stderr=STDOUT)` + 读线程）。`onLine` 每读到一行调一次（CLI 实时显示；可为 nil）。
//
// **闸门挂在这一层的生产实现上**（`system.go` 的 `gatedRunner`），关着时回
// `ErrSubprocessGateClosed`、**一个进程都不起**。
type RunFunc func(argv []string, cwd string, env map[string]string, timeoutSeconds int,
	onLine func(string)) (*RunResult, error)

// HTTPRequest 是一次 HTTP 探测的入参（对应参考实现拼出来的那个 `Request` + opener 语义）。
//
// v0.56.108（P1-⑦）：`Method` 与 `Body` 是新增的 —— 参考实现那条 `urllib.request.Request(url)`
// 只发 GET，于是「需要登录/提交表单才能验证的接口」在工具集里完全没有通道（`curl` 属 T2 审批，
// 模型只能绕）。空 `Method` 仍按 GET 处理，老假件与老调用点零改动。
type HTTPRequest struct {
	URL            string
	Method         string // "" 或 "GET" = GET；支持 GET/POST/PUT/PATCH/DELETE/HEAD
	Headers        [][2]string
	Body           []byte // 仅方法带 body 时使用（GET/HEAD 忽略）
	TimeoutSeconds float64
	ReadLimit      int  // `body_chars`；0 = **不读**（`resp.read(...) if body_chars else b""`）
	FollowRedirect bool // false = 不跟随（参考实现挂 `_NoRedirect`）
}

// HTTPResponse 是一次 HTTP 探测的结局。
type HTTPResponse struct {
	Status  int
	Headers [][2]string
	Body    []byte // 最多 `ReadLimit+1` 字节（**截断判据在调用方**）
}

// HTTPStatusError 是"4xx/5xx 仍要拿到 body"那条路。
//
// 参考实现抓的是 `urllib.error.HTTPError`（**异常**里带着 code/headers/body）——
// 那是 urllib 的形状，不是 HTTP 的形状。Go 的生产原语走 `net/http`（4xx/5xx 是**正常响应**），
// 所以这个类型只服务"注入的假件/别的传输层"，`HTTPProbe` 认它并按响应处理。
type HTTPStatusError struct {
	Status  int
	Headers [][2]string
	Body    []byte
}

func (e *HTTPStatusError) Error() string {
	return "HTTPError: HTTP " + strconv.Itoa(e.Status)
}

// PyNetError 是"网络原语失败"的最小对位：Python 的异常类名 + 正文。
//
// 为什么需要：`http_probe` 的失败文案是 `f"{type(exc).__name__}: {exc}"` ——
// **类名会进用户可见文本**（`ConnectionRefusedError: [Errno 111] Connection refused`）。
// Go 的 error 没有类名，所以由原语显式带上（生产实现按 `syscall` 错误码映射）。
type PyNetError struct {
	Name string
	Msg  string
}

func (e *PyNetError) Error() string { return e.Name + ": " + e.Msg }

// HTTPFunc 是"发一次 HTTP 请求"的生产原语（闸门挂它的生产实现上）。
type HTTPFunc func(req HTTPRequest) (*HTTPResponse, error)

// BgLauncherFunc 在**后台**起一个常驻进程并把 stdout/stderr 都重定向到 `logPath`
// （对应 Python 的 `Popen(..., stdout=log_handle, stderr=STDOUT, start_new_session=True)`），
// 返回 pid。**闸门同样挂在它的生产实现上**（关着时一个进程都不起）。
type BgLauncherFunc func(argv []string, cwd string, env map[string]string,
	logPath string) (int, error)

// DirEntry 是"列一层目录"的单个条目（`Path.iterdir()` 的最小对位）。
//
// 为什么需要单独一个类型：`AllFiles` 是 **rglob** 且**跳过目录**
// （见 `systemFS.AllFiles` 里的 `if entry.IsDir() { return nil }`），
// 所以空目录、纯目录层级在 `AllFiles` 里**完全不可见** —— 而"Docker 挂载点
// 是个空目录"正是历史上真实踩过的坑。列目录必须是独立原语。
type DirEntry struct {
	Name  string
	IsDir bool
}

// FS 是"读/写这台机器"的原语（读**写**两面 —— 只读工具只用读的那半）。
//
// `AllFiles` 对应 `Path(root).rglob(pattern)`：**枚举顺序不是契约**
// （参考实现也没有排序；金标里的假件按声明序返回，Go 侧照做）。
// `ReadDir` 对应 `Path(path).iterdir()`：**同样不保证顺序**，
// 需要可复现输出的工具自己排序（`list_dir` 就自己排）。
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

// CommandAudit 是审计落库的**可选**第二面：命令**开跑那一刻**先落一行、结束时回填真退出码
// （v0.56.164，`CURRENT.md` 下一轮候选 ⑪）。
//
// 为什么是可选接口而不是往 `AuditStore` 里加方法：`AuditStore` 有三个实现（`internal/web`
// 的 `auditStoreAdapter`、`internal/eval` 的 `auditStore`、`tools` 的金标假件），往里加方法
// 就是全树改签名 + 假件跟着动。而"启动那一刻就看得见"只有真库能兑现（假件没有行 id 可回填）
// ⇒ 没实现这一面的装配**一个字节都不变**：`auditCommand` 那条老路照旧在**结束时**一次性落库。
//
// ⚠ 实现了这一面就**不许**再走 `AddCommand`：先 start 后 finish 才是"一行账"，两条都走会在
// `commands` 里留下两条同样的记录。
type CommandAudit interface {
	// StartCommand 先落一行（`exit_code` 为 NULL = 还在跑），返回行 id 供结束/撤销时定位。
	StartCommand(sessionID string, argv []string, tier int, approval string) (int64, error)
	// FinishCommand 给一条命令收尾。`endReason != ""` = 本次没拿到退出码但知道为什么
	// （超时 / 空闲切断 / 用户中止 / 起不来，取值见 `EndReason*`）；`exitCode != nil` = 正常结束；
	// 两者都没有 = 空操作（与 `AddCommand(..., nil)` 逐字同义）。
	//
	// 写 `end_reason` 的那一路 `exit_code` 保持 NULL —— 这不是"还在跑"，是"结束了但没码"，
	// `Store.OpenCommands` 用两条条件把两者分开。
	FinishCommand(id int64, exitCode *int, endReason string) error
	// DiscardCommand 撤掉预落的那一行：命令**根本没起来**（闸门关着 / 权限拒绝在这一步之后才
	// 有结论）。留一条 NULL 就是凭空告诉人"它还在跑"。
	DiscardCommand(id int64) error
}

// EventSink 是事件总线的接缝（只有 `log_line` 这一种）。
type EventSink interface {
	EmitLogLine(line string)
}

// StateWarner 是事件总线的**可选**第二面：`state_warning`（v0.56.103，P2-⑦ 判据①）。
//
// 为什么做成**可选接口**而不是往 `EventSink` 里加方法：`EventSink` 有三个实现
// （`internal/web` 的 `logLineSink`、`internal/eval` 的同名适配器、金标假件），
// 往里加方法就是一次全树改签名 + 金标假件跟着动。类型断言只在**要把话推出去**的
// 那几处发生，没实现这一面的装配（`agent` 生产路径的 `Events: nil`、金标假件）
// **一个字节都不变** —— 与 `Deps.Require()` 那种"少一个就 panic"的硬注入点相反：
// 这个通道缺了只会少一条消息，不会让任何判据假绿。
type StateWarner interface {
	EmitStateWarning(message string)
}

// BgRecorder 是 `procs.record` 的接缝（后台启动的服务进程登记；可为 nil = 不登记）。
type BgRecorder interface {
	Record(pid int, root string, cwd string, argv []string, sessionID string,
		sessionDir string, port int, logPath string, label string)
}

// KBSearcher 是知识库检索入口的接缝（`kb.search.get_kb(config)` 返回的那个对象）。
//
// 生产实现是 `*kb.KnowledgeBase`（`internal/kb`）：本地面（签名 fast-path + BM25 + RRF）
// 全在那边，`Close()` 必须被调用（参考实现靠 GC 收连接，Go 侧显式关）。
type KBSearcher interface {
	Search(rawError string, topK int) (*kb.SearchResult, error)
	Close()
}

// Deps 是这一层的注入面（对应参考实现里那些"读机器 / 写机器 / 起子进程 / 出网"的模块级名字）。
type Deps struct {
	// FS 读/写这台机器（`Path.*` 的读面 + `write_text`/`mkdir`/`unlink` 的写面）。
	FS FS
	// ExpandUser `Path(p).expanduser()`（读 HOME —— 环境依赖，所以也是注入点）。
	ExpandUser func(path string) string
	// Platform `sys.platform` 口径的宿主平台（决定 `shellenv` 的切词与 `cmd /c` 归一）。
	Platform func() string
	// Runner 子进程原语（**生产实现挂闸门**）。
	Runner RunFunc
	// RunText 一次性捕获输出的子进程原语（`logs_fetch`；**同一道闸门**）。
	RunText RunTextFunc
	// BgLauncher 后台常驻进程原语（**生产实现挂同一道闸门**）。
	BgLauncher BgLauncherFunc
	// HTTP 出网原语（**生产实现挂闸门**）。
	HTTP HTTPFunc
	// Env `os.environ`（执行命令时注入的环境基底）。
	Env func() map[string]string
	// Compose `services.compose.resolve_compose(config)`。
	Compose func(config map[string]any) []string
	// Toolchain `toolchain.toolchain_env(config)`（用户级安装 + shim 目录进 PATH）。
	Toolchain func(config map[string]any) map[string]string
	// Now 时钟（后台日志名里的 `int(time.time())`）。
	Now func() int64
	// UUID 后台日志临时名里的 `uuid4().hex[:6]`。
	UUID func() string
	// Events 事件总线（可为 nil —— 没有订阅者时参考实现也不会 emit 出东西）。
	Events EventSink
	// Pids `procs.record`（可为 nil —— 参考实现整段包在 `suppress(Exception)` 里）。
	Pids BgRecorder
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以只跑关着的那条路）。
	GateEnv func(string) string
	// Verify 验证引擎接缝（`verify/engine.py` 的 8 条策略 + 两个等待 + 事件语义化）——
	// `verify_probe` / `wait_service_ready` / `service_events` 三个工具用它。
	Verify VerifyEngine
	// ClusterPlan `k8s_env.cluster_plan`（`env_plan` 的 k8s/helm 分支）。
	ClusterPlan func(config map[string]any) (k8senv.Plan, error)
	// ResolveTool `toolchain.resolve(key, root, config)`（`env_plan` 的 local 分支）。
	ResolveTool func(key string, root *string, config map[string]any) (*toolchain.Plan, error)
	// GetKB `kb.search.get_kb(config)`（`kb_search` 的检索入口；**配置是参数** ——
	// 参考实现就是 `get_kb(ctx.config)`，所以这条缝按 config 收，不能收成"无参工厂"）。
	GetKB func(config map[string]any) (KBSearcher, error)
	// ProjectIssues `kb.search.search_project_issues(repo, raw_error, top_k=3)` ——
	// **真出网**（GitHub Search API）；生产实现走 `internal/kb`，闸门在那边。
	ProjectIssues func(repo string, rawError string, topK int) ([]*kb.Issue, error)
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（docs §10.4 第 69 条：
// 值类型装箱进 `any` 之后永远不等于 nil）。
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

// Cap 按 `ctx.ToolOutputChars` 做证据优先截断（`_cap`）。
func Cap(ctx *ToolContext, text string) string {
	limit := MaxOutput
	if ctx != nil && ctx.ToolOutputChars > 0 {
		limit = ctx.ToolOutputChars
	}
	return Tail(text, limit)
}

// Tail 是**证据优先截断**（`_tail`）：长输出**不能恰好砍掉异常首行**。
//
// 规则（逐字照抄参考实现）：
//   - 命中报错标记 → 保留"标记前 120 字起的上下文 + 末尾"，中间显式标注省略多少字符；
//   - 未命中 → 首 25% + 末 75%（头尾都留）；
//   - 两段重叠 → 直接给尾部（**参考实现在这里会打印负数省略量，Go 照抄**）；
//   - 省略处一律显式标注（静默丢内容会让模型看不到根因）。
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
		if start+len(head) >= len(runes)-tailLen { // 两段重叠 → 直接给尾部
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

// ── 未迁移的响亮登记 ────────────────────────────────────────────────────────

// **P2 第二十四块：这张表**空了**。**
//
// 历史：P2 第二十块有 5 个（`verify_probe` / `env_plan` / `wait_service_ready` /
// `service_events` / `kb_search`），第二十一块销掉 4 个，这一轮 `kb_search` 接上了
// `internal/kb` 的真实现 —— 于是 `internal/tools` 的**未迁移清单归零**。
//
// **机制保留**（不是删掉）：`IsNotMigrated` / `NotMigratedOutput` / `notMigratedHandler`
// 还在，是因为它回答的是"这个工具这一轮有没有替身"——将来新工具接不上依赖时，
// 往这张表里加一条就自动获得"点名模块 + 用户可见的响亮失败"，
// 而不是让作者临时造一个**静默返回成功值**的桩（那正是这条纪律要防的东西）。
// `NotMigratedTools()` 让"归零"这件事**可断言**（守卫单测 + 真机验收都对它下断言）。
var notMigratedTools = map[string]string{}

// NotMigratedTools 如实回答"现在还有哪些工具没迁"（**排序输出**，验收按它逐条对账）。
func NotMigratedTools() []string {
	out := make([]string, 0, len(notMigratedTools))
	for name := range notMigratedTools {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// IsNotMigrated 如实回答"这个工具这一轮是不是还没迁"（装配守卫与验收都用它）。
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

// ToolNamePattern 是工具名正则的**文本**（常量表进契约）。
func ToolNamePattern() string { return toolNameRE.String() }

// notMigratedHandler 给未迁移的工具生成一个"响亮失败"的处理器。
func notMigratedHandler(name string) HandlerFunc {
	return func(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
		return ToolResult{OK: false, Output: NotMigratedOutput(name)}
	}
}
