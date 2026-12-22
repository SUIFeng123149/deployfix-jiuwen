// Package verify 是**验证引擎**（参考实现 `verify/engine.py`，825 行）：
// 按部署方式执行健康探测，回答"**这次部署到底算不算成功**"。
//
// # 判据（`prompt.md` §3.6：8 种策略，成功判据写死 —— 一条都不许放宽）
//
//	verify_compose     up -d 退出码 0 → 稳定性窗口内全部 Up/healthy（(unhealthy)/(health: starting)/
//	                   (paused) 判不健康、ps 输出为空判不健康）+ 重启计数不增长 → origin=ports 的
//	                   每个端口 OPEN（有 http_path 再打一次 HTTP）
//	verify_dockerfile  docker build 退出码 0 → 容器 10s 后仍 Up → 镜像声明 EXPOSE 时映射空闲端口 →
//	                   端口 OPEN → HTTP 判定（注意：>=300 会被 urllib 折成 HTTPError → "失败"）
//	verify_script      有端口目标 → 每个端口 OPEN；**一个目标都没有 → 直接失败**
//	                   （"未见任何观测目标"不许当成功 —— v0.56.99 收紧，见 `script.go`）
//	verify_local       **有端口目标 → 端口是权威**；只有 pid 时 → 至少一个存活；
//	                   既无端口也无 pid → 直接失败（"什么都没启动"不算成功）
//	verify_services / verify_systemd  单元 active（Windows RUNNING）+ 端口 OPEN；
//	                   宿主没跑 systemd → 降级为纯端口探测（环境限制不算部署失败）
//	verify_k8s         匹配到的 Pod **全部 Ready**；无 kubectl / 集群不可达 → 降级（不算失败）
//	verify_helm        每个 release status == deployed + 各命名空间 Pod 无"未就绪且非 Succeeded"
//
// # 闸门（默认全关，挂在生产原语上；§10.4 第 108 条）
//
//	子进程  DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（常量名与 intake / compose / reuse /
//	        envfingerprint / sandbox / tools / k8senv **逐字节相同**）
//	出网    DEPLOYFIX_VERIFY_ALLOW_NETWORK（TCP 连接 / HTTP / 取空闲端口 —— 本层新增的同类闸门）
//
// 关着时如实"未执行 / 未探测"、**不返回**参考实现里"试过了都失败"那个形状
// （"端口 CLOSED" 会让用户以为服务真的没起来，§10.4 第 55 条）。
// 落痕哨兵 `ExternalCalls()` / `NetworkCalls()` 关着时恒 0。
package verify

import (
	"errors"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/containercli"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
)

// ── 常量（本身是契约，进金标 constants）─────────────────────────────────────

// HTTPRetryHTTPS 是"服务在回应但不是纯 http 响应"的异常类名 —— 只有这几类才回退试 https；
// 连接级失败（拒绝/超时）与协议无关，不回退。
var HTTPRetryHTTPS = []string{
	"BadStatusLine", "RemoteDisconnected", "IncompleteRead",
	"ConnectionResetError", "ConnectionClosedError",
}

// EventActions 是 k8s 事件原因 → 可行动建议（`_EVENT_ACTIONS`，逐字照抄）。
var EventActions = []struct {
	Reason string
	Action string
}{
	{"ImagePullBackOff", "镜像拉取失败：检查镜像地址/网络，或换源（kubectl set image 走审批）"},
	{"ErrImagePull", "镜像拉取失败：检查镜像地址/网络，或换源"},
	{"FailedToPullImage", "镜像拉取失败：检查镜像地址/网络，或换源"},
	{"OOMKilled", "容器被 OOM 杀死：调大 resources.limits.memory 或定位内存泄漏"},
	{"BackOff", "容器反复重启：查看 kubectl logs 定位崩溃原因"},
	{"CrashLoopBackOff", "容器启动即崩：查看 kubectl logs 定位崩溃原因"},
	{"FailedScheduling", "调度失败：检查节点资源/污点/PVC 绑定"},
	{"FailedMount", "挂载失败：检查 PVC/PV/ConfigMap/Secret 是否存在且命名一致"},
	{"ReplicaSetFailure", "ReplicaSet 异常：查看 ReplicaSet 事件与规格"},
	{"InvalidImageName", "镜像名不合法：检查 image 字段拼写"},
	{"Unhealthy", "存活/就绪探针失败：查看 kubectl logs 与 probe 配置"},
}

// KubectlConnectErrors 是"集群不可达/未配置"的 stderr 片段（命中 → 降级，不算部署失败）。
var KubectlConnectErrors = []string{
	"unable to connect", "connection refused", "no configuration",
	"the connection to the server", "missing current-context",
}

// HelmConnectErrors 同上（helm 的两个片段是参考实现里更短的那一份）。
var HelmConnectErrors = []string{
	"unable to connect", "connection refused", "no configuration", "current-context",
}

// ── 闸门 ────────────────────────────────────────────────────────────────────

const (
	// EnvAllowSubprocess 闸门：真起子进程（与其余七处常量**逐字节相同**）。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	// EnvAllowNetwork 闸门：真发起 TCP 连接 / HTTP 请求 / 取空闲端口（本层新增的同类闸门）。
	EnvAllowNetwork = "DEPLOYFIX_VERIFY_ALLOW_NETWORK"
)

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedNetwork 如实回答"出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// ErrSubprocessGateClosed / ErrNetworkGateClosed 是两个单例。
var (
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
	ErrNetworkGateClosed    = GateClosedError{Env: EnvAllowNetwork, What: "网络探测"}
)

// ErrRunTimeout 是"子进程超时"的哨兵（对应 `subprocess.TimeoutExpired`）。
//
// **必须与"起不来"（ENOENT 等）分开**：参考实现只对超时给出专门文案
// （"compose up 超时（300s）…"），别的 OSError 一律上抛。
var ErrRunTimeout = errors.New("命令超时")

// ExecutableNotFoundError 对应 Python 的 `FileNotFoundError`。
type ExecutableNotFoundError struct{ Path string }

func (e ExecutableNotFoundError) Error() string {
	return "[Errno 2] No such file or directory: '" + e.Path + "'"
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

// RunResult 是一次子进程的结局。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

// RunFunc 是子进程原语（`subprocess.run`；**生产实现挂闸门**）。
//
// **签名是冻结契约，不许加 env 参数**（M2 · A6）：76 个金标域里有二十多条 `calls` 逐条
// 冻着它的入参形状，加一格等于把每一条都改掉。带环境的那一次调用走**可选**原语
// `RunWithEnv`（见 `Deps.EnvOf`）：没接这格的原语 = 回落本函数，行为逐字节不变。
type RunFunc func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error)

// RunWithEnvFunc 是**可选**的"带环境变量"子进程原语（M2 · A5/A6）。
//
// **nil 是正常的、也是默认的**：没接它的时候，所有调用点都走 `RunFunc`（行为逐字节不变）。
// 生产装配在 `System()` 里接上它（`proc.Options.Env`），于是 `COMPOSE_FILE` 这类
// **只对本项目子进程生效**的环境变量才有地方落地。
//
// env 为 nil / 空 ⇒ 与 `RunFunc` 完全同义（继承父进程环境）。
type RunWithEnvFunc func(argv []string, cwd string, env map[string]string,
	timeoutSeconds int) (*RunResult, error)

// ConnectFunc 是"TCP 可连"原语（`socket.create_connection`；**生产实现挂出网闸门**）。
type ConnectFunc func(host string, port int, timeoutSeconds float64) error

// HTTPDoer 是一次 HTTP 探测的句柄（参考实现里 `opener.open(...)` 那一半）。
type HTTPDoer interface {
	// Open 返回状态码；失败回 error（**类名进用户可见文本**，见 PyNetError）。
	Open(url string, timeoutSeconds float64) (int, error)
}

// HTTPFactory 是"建一个 opener"的原语（**在探测循环之外只建一次** —— 建几次也是契约）。
type HTTPFactory func() HTTPDoer

// FreePortFunc 是"要一个空闲宿主端口"的原语（bind 0 → 取号 → 释放）。
type FreePortFunc func() (int, error)

// IsElevatedFunc 返回 `winservice.is_elevated()` 的两半：值 + 知不知道（None）。
type IsElevatedFunc func() (bool, bool)

// WindowsPlan 是 `winservice.plan_install` 结果里本层读的那几个字段。
type WindowsPlan struct {
	Mechanism     string
	Files         []string
	Steps         [][]string
	ElevatedSteps [][]string
}

// PlanInstallFunc 是 `winservice.plan_install` 的接缝（**不执行任何东西**）。
//
// 生产实现只迁了本层用到的两个机制（`scm` / 启动文件夹）；其余机制**响亮回 error**
// （点名 `winservice.py` 未迁的那几支）—— 见 `winservice.go`。
type PlanInstallFunc func(name string, command string, platform string, elevated bool,
	prefer string) (WindowsPlan, error)

// ServiceStateFunc 是 `winhost.service_state` 的接缝。
type ServiceStateFunc func(name string) (state string, exists bool)

// Deps 是这一层的注入面（**16 个注入点**）。
type Deps struct {
	// Run 子进程原语（`subprocess.run`；**生产实现挂子进程闸门**）。
	Run RunFunc
	// Which `shutil.which`。
	Which func(name string) string
	// Connect TCP 可连探测（**挂出网闸门**）。
	Connect ConnectFunc
	// HTTP 建 opener 的工厂（**挂出网闸门**）。
	HTTP HTTPFactory
	// FreePort 取一个空闲宿主端口（bind 0 —— 也是网络原语，**挂出网闸门**）。
	FreePort FreePortFunc
	// Sleep `time.sleep`（假时钟要能把它变成"推进虚拟时间"）。
	Sleep func(seconds float64)
	// Monotonic `time.monotonic`（超时/轮询次数的判据）。
	Monotonic func() float64
	// IsDir 只用于 `_systemd_running` 的 `/run/systemd/system`。
	IsDir func(path string) bool
	// NativeWindows `winhost.native_windows`。
	NativeWindows func() bool
	// PidAlive `winhost.pid_alive`（Windows 侧的存活判定）。
	PidAlive func(pid int) bool
	// Kill POSIX 侧 `os.kill(pid, 0)` 的存活判定（**只发 0 号信号**，不起进程不出网）。
	Kill func(pid int) error
	// ServiceState `winhost.service_state`。
	ServiceState ServiceStateFunc
	// IsElevated `winservice.is_elevated`。
	IsElevated IsElevatedFunc
	// PlanInstall `winservice.plan_install`。
	PlanInstall PlanInstallFunc
	// ResolveCompose `services.compose.resolve_compose`（`with_file` 是纯函数，用真实现）。
	ResolveCompose func() []string
	// Getenv 读环境变量。v0.56.120：形态预检要认 `COMPOSE_PROJECT_NAME` ——
	// compose 的项目名优先级是「`-p` > `COMPOSE_PROJECT_NAME` > 文件里的 `name:` > 目录名」，
	// 前两档以前一档都没读（`-p` 由 v0.56.119 补上）。**不要**在包里直接 `os.Getenv`：
	// 那样单测只能靠改进程环境，而进程环境是全局的（同一条 `go test` 里会互相污染）。
	Getenv func(string) string

	// RunWithEnv 是**可选**的"带环境变量"子进程原语（M2 · A5/A6）。
	//
	// **nil ⇒ 所有调用点走 `Run`，行为逐字节不变**（金标假件不设它 ⇒ `calls` 台账一个字节
	// 都不多）。生产装配（`System`）接上它：`proc.Options.Env` 那一格是唯一能真正把环境
	// 传给子进程的地方（`RunFunc` 没有 env 参数，见那里的注释）。
	RunWithEnv RunWithEnvFunc

	// EnvOf 是**可空环境缝**（M2 · A6）：返回"这一次子进程该带的环境变量"。
	//
	// **nil ⇒ 行为逐字节不变**（金标 `compose` / `dockerfile` 域的 `calls` 与 env 一个字节
	// 都不改：假件不设它 ⇒ 生产原语收不到第二份环境）。生产装配（`System`）接真实环境。
	//
	// 为什么必须是这条缝、而不是改 `RunFunc` 签名：
	// `RunFunc(argv, cwd, timeoutSeconds)` 是**冻结契约**（参考实现的 `subprocess.run` 对位，
	// 76 个金标域里有 20+ 条 `calls` 逐条冻着它的入参形状）。给它加 env 参数会把每一条
	// 已冻结的调用记录都改掉。所以环境走"原语之外的第二条缝"：调用点把
	// `deps.EnvOf()` 的结果交给**可选**原语 `RunWithEnv`（nil 时回落老 `Run`）。
	//
	// **只有需要按项目区分的少数调用点**（compose 那三条命令）读它 —— 其余路径一律走
	// 老 `Run`，连"多算一次 env"都不发生（这就是"默认逐字节不变"的落地方式）。
	//
	// ⚠ 风险（卡里点名写在实现注释里）：`COMPOSE_FILE` 是**环境变量**，一旦泄漏到用户
	// 其它 compose 调用就会改它们的工程 ⇒ 这一格只装「本项目子进程」的环境，且
	// `ComposeEnv` 只在**本项目确实有多份文件**时才往里面放 `COMPOSE_FILE`。
	EnvOf func() map[string]string

	// ComposeDiscovery 是 compose 工程的**只读发现缝**（M2 · A5/A6 的可空缝）。
	//
	// 返回"这个主 compose 文件所在的工程由哪几份文件组成、文件里声明了哪些 profile"。
	//
	// **nil ⇒ 一道发现都不做**：`composeInvocationOf` 按"单文件、无 profile"处理，
	// 于是 argv 与 env 与改造前**逐字节相同**（金标假件不设它 ⇒ 一次 `os.Stat` 都不发生、
	// `calls` 台账一个字节都不多）。生产装配（`System`）接 `compose.SystemDiscover`。
	//
	// 它**不是注入点**（没有"漏接就造出假结论"这一档：空值 = 既有行为，与 `DeepCluster`
	// 同族）；与 `EnvOf` / `RunWithEnv` 一起构成 A5/A6 的三条可空缝。
	ComposeDiscovery ComposeDiscovery

	// ContainerBackend 问「本机 compose 后端是什么」（P4 · M0 的**可空缝**）。
	//
	// 返回归一后的后端名："docker" / "podman" / "nerdctl"；空串 = 不知道。
	//
	// **为什么必须是一条可空缝**：那串 `docker build / run / rm / image inspect` 是写死的
	// docker CLI，而金标 dockerfile 域逐条对账 `calls` —— 业务代码里每多问一次后端就多一次
	// resolve_compose 调用，金标当场红。**缝为空 = 不问后端 ⇒ 老路径一个调用都不多做**
	// （金标假件就是这么跑的）；生产装配（`System`）永远接上它。
	//
	// P4′（M1）：生产装配的实现已改为 `containercli.Resolve(composeDeps).Name` ——
	// 与 `Container` 是同一件事的两档（这里只给名字，因此不必在装配期起探测子进程）。
	//
	// **为什么它不算注入点**：它没有「漏接会造出假结论」这一档 —— 空值就是既有行为
	// （只认 docker CLI），与 `DeepCluster` 同族。
	ContainerBackend func() string

	// Container 是**容器后端 API 的显式注入缝**（P4′ · M1）：
	// `internal/containercli` 的 `Backend`（CLI 名 + compose 命令前缀）。
	//
	// nil ⇒ **缝为空**：`verify` 里那些容器命令按 `containercli.Default()` 造 argv，
	// 也就是**改造前的 docker 字面量** —— 金标 `compose` / `dockerfile` 域的 `calls`
	// 因此一个字节都不变（假件不设这一格）。生产装配**不**在 `System()` 里填它
	// （装配期探测会起子进程），而是走下面那条惰性缝 `ContainerBackend`；需要把
	// 「整条后端结论」（含 compose 命令前缀）注入进来的调用方/测试才填它。
	//
	// **与 ContainerBackend 的关系**：两者是同一件事的两档 —— `Container` 给完整结论，
	// `ContainerBackend` 只给名字（生产惰性、单测方便）。取值顺序：`Container` 优先；
	// 都没给 ⇒ docker 字面量（= 今天的行为，**不猜**）。
	Container *containercli.Backend

	// DeepCluster 是否在 Pod 就绪之后再查一层「用户真的打得开吗」（Service 端点 /
	// Ingress 后端 / TLS 证书）。**不是注入点**：它没有 nil 态，零值就是老行为 ——
	// 金标假件不设它 ⇒ kubectl 调用序列与文案逐字节不变；生产装配（`System`）恒置 true。
	//
	// 为什么要有这个开关：`VerifyK8s` 的判据是「Pod Ready」（金标 90 条冻着那个形状），
	// 而多查三条 kubectl 会让每一例的 `calls` 序列都变 ⇒ 老行为必须原样保留，
	// 新行为只从生产装配走（见 `k8sdeep.go`）。
	DeepCluster bool
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 条）。
func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Run == nil, "Run")
	add(d.Which == nil, "Which")
	add(d.Connect == nil, "Connect")
	add(d.HTTP == nil, "HTTP")
	add(d.FreePort == nil, "FreePort")
	add(d.Sleep == nil, "Sleep")
	add(d.Monotonic == nil, "Monotonic")
	add(d.IsDir == nil, "IsDir")
	add(d.NativeWindows == nil, "NativeWindows")
	add(d.PidAlive == nil, "PidAlive")
	add(d.Kill == nil, "Kill")
	add(d.ServiceState == nil, "ServiceState")
	add(d.IsElevated == nil, "IsElevated")
	add(d.PlanInstall == nil, "PlanInstall")
	add(d.ResolveCompose == nil, "ResolveCompose")
	add(d.Getenv == nil, "Getenv")
	// ContainerBackend / Container **不在这里判**：它们是可空缝（空 = 既有行为），不是注入点
	// （与 `DeepCluster` 同族：零值/空值就是老路径，没有「漏接造出假结论」这一档）。
	if len(missing) > 0 {
		panic("verify: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Connect/HTTP 会把「探不了」当成「端口 CLOSED」、缺 Monotonic/Sleep 超时窗口失效、" +
			"缺 Kill/PidAlive 进程存活判定失真 —— 全是假判据）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 16 }

// PyNetError 是"网络原语失败"的最小对位：Python 的异常类名 + 正文。
//
// 为什么需要：`_http_status` 的失败文案是 `f"{scheme}:{type(exc).__name__}"` ——
// **类名进用户可见文本**（`失败: http:ConnectionRefusedError`），而它又决定"要不要回退试 https"。
type PyNetError struct {
	Name string
	Msg  string
}

func (e *PyNetError) Error() string { return e.Name + ": " + e.Msg }

// pyErrName 取"Python 异常类名"口径的名字。
func pyErrName(err error) string {
	if err == nil {
		return ""
	}
	var netErr *PyNetError
	if errors.As(err, &netErr) {
		return netErr.Name
	}
	return "OSError"
}

// WithFile 复刻 `services.compose.with_file`（纯函数，**用真实现**）。
func WithFile(base []string, composeFile *string) []string {
	out := append([]string{}, base...)
	if composeFile != nil {
		out = append(out, "-f", *composeFile)
	}
	return out
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// pyStr 复刻 `str(x)`（None → "None"，True/False 用 Python 拼写）。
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
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return pyjson.FormatFloat(typed)
	default:
		return ""
	}
}

// pyStrPtr 是 `str(optional_str)`（nil → "None"）。
func pyStrPtr(value *string) string {
	if value == nil {
		return "None"
	}
	return *value
}

// orEmpty 复刻 `a or b`（空串取 b）。
func orEmpty(value string, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func anyContains(haystack string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

// asInt 复刻 `int(x)`（json.Number / float64 / int 都认；nil → 0）。
func asInt(value any) int {
	switch typed := value.(type) {
	case nil:
		return 0
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0
		}
		return parsed
	default:
		if number, ok := value.(interface{ Int64() (int64, error) }); ok {
			if parsed, err := number.Int64(); err == nil {
				return int(parsed)
			}
		}
		return 0
	}
}

func sortedKeysOf(table map[string]int) []string {
	keys := make([]string, 0, len(table))
	for key := range table {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// TableOf 取一个"子表"（`(config or {}).get(key) or {}` 那一档）：不是表 → nil（= 空表）。
//
// 认两种形状：`map[string]any`（Go 侧原生的）与 `*pyjson.Object`（从金标/HTTP 体里解析出来的）。
func TableOf(config map[string]any, key string) map[string]any {
	if config == nil {
		return nil
	}
	value, ok := config[key]
	if !ok || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range typed.Fields() {
			out[field.Key] = field.Value
		}
		return out
	default:
		return nil
	}
}

// ListOf 取一个"列表"（不是列表 → nil）。
func ListOf(config map[string]any, key string) []any {
	if config == nil {
		return nil
	}
	value, ok := config[key]
	if !ok {
		return nil
	}
	if items, ok := value.([]any); ok {
		return items
	}
	return nil
}
