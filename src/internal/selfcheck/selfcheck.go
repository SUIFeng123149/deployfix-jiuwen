// Package selfcheck 是**部署前环境自检**（参考实现 `preflight/selfcheck.py`，923 行）：
// 把"环境没准备好"与"项目部署失败"这两件事在前置阶段分开，给出**三态结论**
// （`ok` / `warn` / `block`），能自动修的当场修，修不了标成"必须人工处理"交给调用方中止。
//
// # 判据（`prompt.md` §3.6 与参考实现的模块 docstring，逐字照抄）
//
//	ok    通过（**或已被自动修复**，见 `Check.Fixed`）
//	warn  能继续，但很可能影响体验（代理干扰、慢盘、内存偏紧…）
//	block **必须人工处理**才能继续（`Check.Manual=true`，调用方列出手动步骤后中止）
//
// # 自动修复的边界（参考实现的原话）
//
//	**只自动做幂等或可回滚的事**（拉镜像、改端口前备份、改换行）；
//	涉及重启宿主、删数据、代填密钥的一律中止并列为"需要你手动完成"。
//
// # ⚠ 闸门（默认全关，挂在**生产原语**上；docs §10.4 第 55 / 108 条）
//
// 这一层要做的三件事——**拉镜像 / 起 Docker Desktop / 改端口**——正是本机事故的原型：
//
//	子进程   DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS   docker info / docker pull / docker tag /
//	         docker image inspect / compose 探测 / **拉起 Docker Desktop（powershell Start-Process）**
//	出网     DEPLOYFIX_SELFCHECK_ALLOW_NETWORK   `_probe_ollama`（本地 Ollama 的 /v1/models）
//	写盘     DEPLOYFIX_SELFCHECK_ALLOW_WRITE     改 compose 宿主端口（+ .bak）/ 同步 meta /
//	         CRLF→LF 改写 / 容器 shim
//
// 关着时：**进门第一步**就如实回"闸门未开 + 点名环境变量"，不碰任何原语，
// **也不返回**参考实现里"试过了、但修复失败"那个形状（那会让用户以为机器上真的试过了）。
// 落痕哨兵 `ExternalCalls()` / `NetworkCalls()` / `WriteCalls()` 关着时恒 0。
//
// # 注入面
//
// `Deps` 的 20 个注入点（`Require()` 逐项点名，§10.4 第 69 条）把"读机器 / 写机器 /
// 起子进程 / 出网"全部换成可替换件；**复用**已迁的层而不是重造判据：
//
//	internal/containerenv  容器环境探测（`Probe`）与 Docker Desktop 拉起（`LaunchDesktop`）
//	internal/compose       compose 命令解析（`ProbeCompose` / `CachedReason`）
//	internal/toolchain     工具链规划 / JDK 规划 / 用户级安装 / 容器 shim
//	internal/intake        `DetectLocalKind`（`local` 子类判定）与 `META_NAME`
//	internal/llm           `_PLACEHOLDER_KEYS`（占位 key 判定）
//	internal/envfingerprint 调用方传进来的指纹（`EnvFacts`，端口/内存/磁盘/代理/环境类型）
//	internal/proc          子进程唯一入口 + 容错解码
//	internal/hostpath      宿主路径词法（`.bak` 落点、`str(Path(x))` 归一，唯一一份）
//	internal/pyyaml        compose 文件解析（`safe_load`）
package selfcheck

import (
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/containercli"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/toolchain"
)

// ── 三态与图标（本身是契约，进金标 constants）───────────────────────────────

const (
	// OK 通过（或已被自动修复）。
	OK = "ok"
	// WARN 能继续，但很可能影响体验。
	WARN = "warn"
	// BLOCK 必须人工处理才能继续。
	BLOCK = "block"
)

// Icon 是结论对应的图标（`_ICON`，逐字照抄 —— 它进 `Report.Summary()`，用户看得见）。
var Icon = map[string]string{OK: "✔", WARN: "⚠", BLOCK: "✖"}

// ContainerForms 是"真的需要 Linux 容器"的部署形态（`CONTAINER_FORMS`）。
var ContainerForms = []string{"compose", "dockerfile", "k8s", "helm", "deps"}

// Constants 把本层的常量表折成保序对象（进金标 `constants`）。
func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("ok", OK), pyjson.F("warn", WARN), pyjson.F("block", BLOCK),
		pyjson.F("icon", pyjson.NewObjectFrom(
			pyjson.F(OK, Icon[OK]), pyjson.F(WARN, Icon[WARN]), pyjson.F(BLOCK, Icon[BLOCK]))),
		pyjson.F("container_forms", pyjson.AsList(ContainerForms)),
	)
}

// ── 结论与报告 ──────────────────────────────────────────────────────────────

// Check 一条自检结论（字段名与声明序 = 参考实现的 `@dataclass Check`）。
type Check struct {
	Key    string
	Title  string
	Status string
	Detail string
	// Fix 修复命令/建议（供人工执行）。
	Fix string
	// Fixed 已自动修复。
	Fixed bool
	// Manual 必须人工介入（自动修复失败或超出边界）。
	Manual bool
}

// ToObject 折成**保序**对象（CLI 表格 / HTTP 响应体 / LLM 消息都读它，§10.4 第 77 条）。
func (c Check) ToObject() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("key", c.Key), pyjson.F("title", c.Title), pyjson.F("status", c.Status),
		pyjson.F("detail", c.Detail), pyjson.F("fix", c.Fix),
		pyjson.F("fixed", c.Fixed), pyjson.F("manual", c.Manual),
	)
}

// Report 一次自检的完整结论（**checks 的顺序就是用户看到的顺序**，那是契约）。
type Report struct {
	Checks []Check
}

// Add 追加一条结论（`Report.add`）。
func (r *Report) Add(check Check) { r.Checks = append(r.Checks, check) }

// Extend 追加一组结论（`report.checks.extend(...)`）。
func (r *Report) Extend(checks []Check) { r.Checks = append(r.Checks, checks...) }

// Blocked 有没有阻断项（`Report.blocked`）。
func (r *Report) Blocked() bool {
	for _, check := range r.Checks {
		if check.Status == BLOCK {
			return true
		}
	}
	return false
}

// FixedChecks 已自动修复的那些（`Report.fixed`）。
func (r *Report) FixedChecks() []Check { return r.filter(func(c Check) bool { return c.Fixed }) }

// ManualChecks 需要人工的那些（`Report.manual`）。
func (r *Report) ManualChecks() []Check { return r.filter(func(c Check) bool { return c.Manual }) }

func (r *Report) filter(keep func(Check) bool) []Check {
	out := []Check{}
	for _, check := range r.Checks {
		if keep(check) {
			out = append(out, check)
		}
	}
	return out
}

// Counts 三态计数（`Report.counts()`：`{ok, warn, block}` 起步，遇到未知状态**追加**到末尾
// —— 这个"追加"口径也照抄，免得将来多一档时两侧的键集不同）。
func (r *Report) Counts() *pyjson.Object {
	keys := []string{OK, WARN, BLOCK}
	tally := map[string]int{OK: 0, WARN: 0, BLOCK: 0}
	for _, check := range r.Checks {
		if _, present := tally[check.Status]; !present {
			keys = append(keys, check.Status)
		}
		tally[check.Status]++
	}
	fields := make([]pyjson.Field, 0, len(keys))
	for _, key := range keys {
		fields = append(fields, pyjson.F(key, tally[key]))
	}
	return pyjson.NewObjectFrom(fields...)
}

// Summary 一句话总结（`Report.summary()`，**逐字照抄**）。
func (r *Report) Summary() string {
	counts := r.Counts()
	number := func(key string) int {
		value, _ := counts.Get(key)
		if n, ok := value.(int); ok {
			return n
		}
		return 0
	}
	text := Icon[OK] + " " + strconv.Itoa(number(OK)) + " 通过 / " +
		Icon[WARN] + " " + strconv.Itoa(number(WARN)) + " 警告 / " +
		Icon[BLOCK] + " " + strconv.Itoa(number(BLOCK)) + " 阻断"
	if fixed := r.FixedChecks(); len(fixed) > 0 {
		text += "｜已自动修复 " + strconv.Itoa(len(fixed)) + " 项"
	}
	if manual := r.ManualChecks(); len(manual) > 0 {
		text += "｜需人工 " + strconv.Itoa(len(manual)) + " 项"
	}
	return text
}

// ToObject 折成保序对象（`checks` 是数组 → **顺序在 JSON 里保得住**）。
func (r *Report) ToObject() *pyjson.Object {
	checks := make([]any, 0, len(r.Checks))
	for _, check := range r.Checks {
		checks = append(checks, check.ToObject())
	}
	fixed := make([]any, 0)
	for _, check := range r.FixedChecks() {
		fixed = append(fixed, check.Title)
	}
	manual := make([]any, 0)
	for _, check := range r.ManualChecks() {
		manual = append(manual, check.Title)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("checks", checks),
		pyjson.F("blocked", r.Blocked()),
		pyjson.F("counts", r.Counts()),
		pyjson.F("summary", r.Summary()),
		pyjson.F("fixed", fixed),
		pyjson.F("manual", manual),
	)
}

// ── 闸门（默认全关）────────────────────────────────────────────────────────

const (
	// EnvAllowSubprocess 闸门：真起子进程（与 intake / compose / reuse / envfingerprint /
	// sandbox / tools / verify / k8senv **逐字节相同**；装配守卫里有相等断言）。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	// EnvAllowNetwork 闸门：真发起 HTTP 请求（本层新增的同类闸门 —— 探测本地 Ollama）。
	EnvAllowNetwork = "DEPLOYFIX_SELFCHECK_ALLOW_NETWORK"
	// EnvAllowWrite 闸门：**写用户的工程目录**（改 compose 端口 + 备份 / 同步 meta /
	// CRLF→LF / 容器 shim）。参考实现把这些叫"幂等或可回滚的自动修复"，
	// 但它们确实改的是用户的文件 —— 默认关着，要改必须显式开门。
	EnvAllowWrite = "DEPLOYFIX_SELFCHECK_ALLOW_WRITE"
)

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedNetwork 如实回答"出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowWrite)
}

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
func GateNote(env string) string {
	return "（自动修复未执行：闸门未开：" + env + "=1）"
}

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// ErrSubprocessGateClosed / ErrNetworkGateClosed / ErrWriteGateClosed 是三个单例。
var (
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
	ErrNetworkGateClosed    = GateClosedError{Env: EnvAllowNetwork, What: "HTTP 探测"}
	ErrWriteGateClosed      = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
)

// ── 子进程原语（`subprocess.run` 的最小对位）───────────────────────────────

// ProcResult 是一次子进程的结局（对应 `subprocess.CompletedProcess` 的 stdout/stderr 字节）。
type ProcResult struct {
	Code   int
	Stdout []byte
	Stderr []byte
}

// ProcError 是"原语自己抛了"（对应 `FileNotFoundError` / `TimeoutExpired` / `OSError`）。
//
// `Kind` 只有三档（`notfound` / `timeout` / 其它 = OSError），因为 `_run` 只按这三档分流。
type ProcError struct {
	Kind string
	Text string
}

func (e *ProcError) Error() string { return e.Text }

// ProcFunc 是**最底层的**子进程原语（`subprocess.run`）。生产实现挂子进程闸门。
//
// `stream=true` 在参考实现里是"继承终端 stdio"（用于 docker pull：用户必须看得见进度）。
// Go 侧做不到继承（统一走 `proc.RunText`，见 system.go::gatedProc 的登记差异），
// 所以 `Run` 会把捕获到的 stderr 末行当理由带出来（v0.56.138）—— 否则用户会看到
// 一句「见上方输出」，而上方什么都没有。
type ProcFunc func(argv []string, timeoutSeconds int, env map[string]string,
	stream bool) (*ProcResult, error)

// RunFunc 是"跑一条命令、拿到 (returncode, 首行)"的原语（= 参考实现的 `_run` 签名）。
type RunFunc func(argv []string, timeoutSeconds int, env map[string]string,
	stream bool) (int, string)

// SimpleRunFunc 是两参形式（`(argv, timeout) → (rc, 首行)`）——
// `container_env.probe` 的 `runner=`、`container_env.launch_desktop` 的 `run=`、
// `services.compose.probe_compose` 的 `runner=` 三处接缝都是这个形状
// （参考实现写的是 `lambda argv, timeout=20: run([...], timeout)`）。
type SimpleRunFunc func(argv []string, timeoutSeconds int) (int, string)

// Run 复刻 `_run`：异常一律转成非零码，绝不冒泡。
//
// 三条映射逐字照抄：`FileNotFoundError → (127, "command not found")`、
// `TimeoutExpired → (124, "timeout > Ns")`、其它 `OSError → (1, str(exc))`。
func Run(d Deps, argv []string, timeoutSeconds int, env map[string]string,
	stream bool) (int, string) {
	result, err := d.Proc(argv, timeoutSeconds, env, stream)
	if err != nil {
		if typed, ok := err.(*ProcError); ok {
			switch typed.Kind {
			case "notfound":
				return 127, "command not found"
			case "timeout":
				return 124, "timeout > " + strconv.Itoa(timeoutSeconds) + "s"
			}
		}
		return 1, err.Error()
	}
	if stream {
		// 参考实现里 `stream=True` 是「继承终端 stdio」，所以回「见上方输出」是真话。
		// Go 侧统一走 `proc.RunText`（登记差异见 system.go::gatedProc），终端上什么都
		// 不会出现 —— 再回这句话就是让人去看一片空白。把捕获到的 stderr 末行当理由
		// 带出来（docker 的真因就在那儿：`Error response from daemon: ...`）；
		// stderr 是空的时候才退回原文案（金标里的 stream 用例都没给 stderr）。
		if reason := lastOutputLine(string(result.Stderr)); reason != "" {
			return result.Code, reason
		}
		return result.Code, "见上方输出"
	}
	raw := result.Stdout
	if len(raw) == 0 {
		raw = result.Stderr
	}
	lines := pytext.SplitLines(pyStrip(decodeOutput(raw)))
	if len(lines) > 0 {
		return result.Code, lines[0]
	}
	return result.Code, ""
}

// lastOutputLine 取最后一行有内容的东西：docker 失败的真因在 stderr 末尾
// （`Error response from daemon: ...`），而进度行混在 stdout 里。太长就截断，
// 免得把一整段 daemon 报错糊进自检表。
func lastOutputLine(text string) string {
	lines := pytext.SplitLines(pyStrip(text))
	for index := len(lines) - 1; index >= 0; index-- {
		line := pyStrip(lines[index])
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 240 {
			return string(runes[:240]) + "…"
		}
		return line
	}
	return ""
}

// SimpleRun 是"只给 argv 与超时"的那一半（`container_env` / `compose` / `launch_desktop`
// 三处接缝都是这个形状）。
func SimpleRun(d Deps, argv []string, timeoutSeconds int) (int, string) {
	return Run(d, argv, timeoutSeconds, nil, false)
}

// ── 文件系统原语（读**写**两面）───────────────────────────────────────────

// FS 是这一层用到的"读机器 / 写机器"原语。
//
// 只读面：`IsFile` / `Exists` / `ReadText` / `ReadBytes`；写面：`WriteText` / `WriteBytes`
// （生产实现的写面挂**写闸门**）；枚举面：`GlobSH`（对应 `sorted(Path(root).rglob("*.sh"))`）。
//
// **枚举顺序不是契约，但"排序"是**（§10.4 第 53 条）：参考实现自己 `sorted()` 了，
// 所以生产实现也必须显式排序 —— 金标里假件按声明序返回，参考实现排完序才进契约。
type FS interface {
	// IsFile `Path(p).is_file()`。
	IsFile(path string) bool
	// Exists `Path(p).exists()`（**目录也算** —— `_needs_linux_containers` 靠这个区别）。
	Exists(path string) bool
	// ReadText `Path(p).read_text(encoding="utf-8", errors="ignore")`。
	ReadText(path string) (string, error)
	// ReadBytes `Path(p).read_bytes()`。
	ReadBytes(path string) ([]byte, error)
	// WriteText `Path(p).write_text(text, encoding="utf-8", newline="\n")`。
	WriteText(path string, text string) error
	// WriteBytes `Path(p).write_bytes(data)`。
	WriteBytes(path string, data []byte) error
	// GlobSH `Path(root).rglob("*.sh")`（**生产实现必须排序**）。
	GlobSH(root string) []string
}

// ── 调用方传进来的环境事实（复用 `internal/envfingerprint` 的结论）────────────

// EnvFacts 是 `run_selfcheck(env=...)` 的那个 `env`。
//
// 它在参考实现里是一个带属性的对象（`EnvFingerprint`），自检只读五个字段：
// 端口占用 / 可用内存 / 剩余磁盘 / shell 代理 / 环境类型。**这正是"复用指纹"的接缝**
// （`internal/envfingerprint.Fingerprint` 直接可转，见 `FactsFromFingerprint`）。
type EnvFacts struct {
	EnvKind    string
	PortsInUse []int
	FreeMemMB  *int
	DiskFreeGB *float64
	ProxyEnv   string
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

// Deps 是这一层的注入面（**20 个注入点**，对应参考实现里那些"读机器 / 写机器 /
// 起子进程 / 出网"的模块级名字与函数参数）。
type Deps struct {
	// Proc 子进程原语（**生产实现挂子进程闸门**）。
	Proc ProcFunc
	// Which `shutil.which`。
	Which func(name string) string
	// Sleep `time.sleep`（假时钟要能把它变成"推进虚拟时间"）。
	Sleep func(seconds float64)
	// Now `time.time`（`_start_docker` 的等待窗口判据）。
	Now func() float64
	// ProbeLLM `_probe_ollama`（`httpx.get`；**生产实现挂出网闸门**）。
	ProbeLLM func(url string, timeoutSeconds float64) (int, string)
	// Prober 是 `_check_llm(prober=...)` 的那个接缝（生产 = `ProbeOllama`；固定 2 秒超时）。
	Prober func(baseURL string) (int, string)
	// FS 读/写这台机器（写面**生产实现挂写闸门**）。
	FS FS
	// Environ `os.environ`（`DEPLOYFIX_API_KEY` 与 NO_PROXY 重试的基底）。
	Environ func() map[string]string
	// Platform `sys.platform`。
	Platform func() string
	// ProbeContainers `container_env.probe(runner=..., use_cache=False)`（复用 `internal/containerenv`）。
	ProbeContainers func(run SimpleRunFunc) *ContainerEnv
	// LaunchDesktop `container_env.launch_desktop(env=..., run=...)`（复用 `internal/containerenv`）。
	LaunchDesktop func(env *ContainerEnv, run SimpleRunFunc) (bool, string)
	// ProbeCompose `services.compose.probe_compose(runner=...)`（复用 `internal/compose`）。
	ProbeCompose func(run SimpleRunFunc) (ComposeProbe, error)
	// ComposeReason `services.compose.compose_reason()`（复用 `internal/compose` 的缓存结论）。
	ComposeReason func() string
	// LoadYAML `yaml.safe_load`（复用 `internal/pyyaml`）。
	LoadYAML func(text string) (any, error)
	// DetectLocalKind `intake.deploy_detect.detect_local_kind(root)`（复用 `internal/intake`）。
	DetectLocalKind func(root string) string
	// GetSpec `toolchain.get_spec(key)`（复用 `internal/toolchain` 的**进程级缓存**那一份；
	// `(nil, err)` = 表读不出来，`(nil, nil)` = 这个 key 不在表里）。
	GetSpec func(key string) (*ToolSpec, error)
	// SupportedVersions `toolchain.supported_versions(spec)`（`[<key>.versions]` 的声明序）。
	SupportedVersions func(spec *ToolSpec) []string
	// JavaPlan `toolchain.java_plan(root, config)`。
	JavaPlan func(root string, config map[string]any) (*pyjson.Object, error)
	// ResolveTool `toolchain.resolve(key, root, config)`（`nil` = 未纳入工具链表）。
	ResolveTool func(key string, root string, config map[string]any) (*ToolPlan, error)
	// PrepareContainerShim `toolchain.prepare_container_shim(spec, config)`（**写盘**）。
	PrepareContainerShim func(spec *ToolSpec, config map[string]any) error
	// InstallTool `_default_tool_installer(spec, config, say)` / `install(..., version=...)`。
	InstallTool func(spec *ToolSpec, config map[string]any, version string,
		progress func(string)) (string, error)
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string

	// RegistryCreds 是 `[registry.credentials]` 的只读视图（M1 · E1 的**可空缝**）。
	//
	// **nil ⇒ 缝为空 = 老路**：`PullImage` 既不解析引用、也不建临时 DOCKER_CONFIG 目录，
	// 子进程的 argv / env / 调用序列与今天**逐字节相同**（金标假件不设这一格）。
	// 生产装配（`System`）永远接上它 —— 没配 `[registry.credentials]` 时它自己回 nil。
	//
	// **为什么它不算注入点**：与 `verify.Deps.Container` 同族 —— 空值就是既有行为，
	// 没有「漏接会造出假结论」这一档（漏接 = 私有仓库凭据不生效，但失败文案里
	// 会如实写「未配置凭据」那一档，不是假绿）。
	RegistryCreds *RegistryCreds

	// Container 是「跟哪个容器后端说话」的完整结论（M1 · P4′ 的**可空缝**）。
	//
	// **nil ⇒ 缝为空 = 老路**：`PullImage` / `StartDocker` 里那几条 `docker …` 字面量原样不动，
	// 子进程 argv 与调用序列与今天**逐字节相同**（金标假件不设这一格）。
	// 生产装配（`System`）接上真实后端 —— 纯 podman / nerdctl 机器上拉镜像才走得通。
	//
	// **为什么它不算注入点**：与 `RegistryCreds` / `verify.Deps.Container` 同族 ——
	// 空值就是既有行为（只认 docker CLI），没有「漏接会造出假结论」那一档。
	Container *containercli.Backend

	// OfflineImageDir 是 `[mirror].offline_images_dir`（M1 · E2 的**可空缝**）。
	//
	// 空串 ⇒ 离线包整段不做：`PullImage` 一个 `docker load` 都不多起，调用序列逐字节同今天。
	// 非空 ⇒ 拉取前先在该目录找 `<image-short>[-<tag>].tar`（也认 `docker save` 的默认名），
	// 命中就 `docker load -i` + `docker tag` 回原引用；坏 tar **如实报错**，不静默回落联网。
	//
	// 与 RegistryCreds 同族：空值 = 老路径，不是注入点。
	OfflineImageDir string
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
	add(d.Proc == nil, "Proc")
	add(d.Which == nil, "Which")
	add(d.Sleep == nil, "Sleep")
	add(d.Now == nil, "Now")
	add(d.ProbeLLM == nil, "ProbeLLM")
	add(d.Prober == nil, "Prober")
	add(d.FS == nil, "FS")
	add(d.Environ == nil, "Environ")
	add(d.Platform == nil, "Platform")
	add(d.ProbeContainers == nil, "ProbeContainers")
	add(d.LaunchDesktop == nil, "LaunchDesktop")
	add(d.ProbeCompose == nil, "ProbeCompose")
	add(d.ComposeReason == nil, "ComposeReason")
	add(d.LoadYAML == nil, "LoadYAML")
	add(d.DetectLocalKind == nil, "DetectLocalKind")
	add(d.GetSpec == nil, "GetSpec")
	add(d.SupportedVersions == nil, "SupportedVersions")
	add(d.JavaPlan == nil, "JavaPlan")
	add(d.ResolveTool == nil, "ResolveTool")
	add(d.PrepareContainerShim == nil, "PrepareContainerShim")
	add(d.InstallTool == nil, "InstallTool")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("selfcheck: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Proc 一个探针都跑不出去、缺 GateEnv 闸门判定失效、缺 FS 的写面等于" +
			"自动修复静默失效、缺 ProbeContainers / ProbeCompose / JavaPlan 会把结论判成" +
			"「本机什么都没有」—— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 22 }

// ── 复用的外部类型别名（避免本层再抄一份）──────────────────────────────────

// ContainerEnv 是 `internal/containerenv.Env` 的别名（容器环境探测结论）。
//
// 用别名而不是包装类型：自检只**读**它（`ostype` / `server_version` / `daemon_ok` /
// `docker_cli` / `ready` / `headline` / `steps` / `detail` / `state`），
// 判据本身仍长在 `internal/containerenv` 里（**不重造**）。
type ContainerEnv = containerenv.Env

// ComposeProbe 是 `internal/compose.Probe` 的别名（compose 命令 + 版本 + 说明）。
type ComposeProbe = compose.Probe

// ToolSpecs 是 `internal/toolchain.Specs` 的别名（那一张工具链表）。
type ToolSpecs = toolchain.Specs

// ToolSpec 是 `internal/toolchain.Spec` 的别名（本层只读它的
// `key` / `title` / `version` / `executable` / `container_image`）。
type ToolSpec = toolchain.Spec

// ToolPlan 是 `internal/toolchain.Plan` 的别名（本层只读 `title` / `kind` / `detail`）。
type ToolPlan = toolchain.Plan

// decodeOutput 是"子进程原始输出 → 文本"的唯一口径（`proc.DecodeOutput`：
// UTF-8 → GBK → CP936 → Big5 → locale 强制替换；纯函数，**不注入**）。
func decodeOutput(raw []byte) string { return proc.DecodeOutput(raw) }

// ── 小工具（Python 文本语义，逐条对齐）─────────────────────────────────────

// pyStrip 复刻 `str.strip()`：去首尾空白 + `\x1c`–`\x1f` 四个信息分隔符。
func pyStrip(text string) string {
	cut := func(r rune) bool {
		if r >= 0x1c && r <= 0x1f {
			return true
		}
		switch r {
		case ' ', '\t', '\n', '\v', '\f', '\r', 0x85, 0xa0:
			return true
		}
		return r == 0x200b || r == 0x2028 || r == 0x2029 || r == 0x202f || r == 0x205f || r == 0x3000
	}
	return strings.TrimFunc(text, cut)
}

// pyStr 复刻 `str(x)`（**不是 JSON 表示**：`None` / `True` / 容器走 repr，§10.4 第 125 条）。
func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	default:
		return pyRepr(value)
	}
}

// pyRepr 复刻 `repr(x)`（只有容器与数字会走到这里）。
func pyRepr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return pytext.Repr(typed)
	case []any:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			items = append(items, pyRepr(item))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case []string:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			items = append(items, pytext.Repr(item))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case *pyjson.Object:
		items := make([]string, 0, typed.Len())
		for _, field := range typed.Fields() {
			items = append(items, pytext.Repr(field.Key)+": "+pyRepr(field.Value))
		}
		return "{" + strings.Join(items, ", ") + "}"
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		items := make([]string, 0, len(keys))
		for _, key := range keys {
			items = append(items, pytext.Repr(key)+": "+pyRepr(typed[key]))
		}
		return "{" + strings.Join(items, ", ") + "}"
	default:
		return canonicalScalar(value)
	}
}

// pyOr 复刻 Python 的 `x or fallback`（**假值表**，不是"有没有这个键"；§10.4 第 127 条）。
func pyOr(value any, fallback any) any {
	if isFalsy(value) {
		return fallback
	}
	return value
}

// isFalsy 复刻 Python 的真值判定（`None` / `False` / `0` / `""` / 空容器都是假）。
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
	case []string:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	case *pyjson.Object:
		return typed == nil || typed.Len() == 0
	default:
		return false
	}
}

// canonicalScalar 是 `repr()` 兜底（数字等标量）：走 JSON 的紧凑表示。
//
// **登记在案**：`repr(3.0)` 是 `"3.0"`、`repr(3)` 是 `"3"`，本函数与之一致；
// 但 Python 的 float repr 是 `repr` 最短往返，本函数是 `pyjson.FormatFloat` ——
// 本层会让数字进 `repr` 的位置只有 compose 端口项（整数）。
func canonicalScalar(value any) string {
	text, err := pyjson.Serialize(value)
	if err != nil {
		return ""
	}
	return text
}
