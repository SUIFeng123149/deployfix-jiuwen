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

var HTTPRetryHTTPS = []string{
	"BadStatusLine", "RemoteDisconnected", "IncompleteRead",
	"ConnectionResetError", "ConnectionClosedError",
}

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

var KubectlConnectErrors = []string{
	"unable to connect", "connection refused", "no configuration",
	"the connection to the server", "missing current-context",
}

var HelmConnectErrors = []string{
	"unable to connect", "connection refused", "no configuration", "current-context",
}

// ── 闸门 ────────────────────────────────────────────────────────────────────

const (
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

type RunFunc func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error)

type RunWithEnvFunc func(argv []string, cwd string, env map[string]string,
	timeoutSeconds int) (*RunResult, error)

type ConnectFunc func(host string, port int, timeoutSeconds float64) error

type HTTPDoer interface {
	Open(url string, timeoutSeconds float64) (int, error)
}

type HTTPFactory func() HTTPDoer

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

type PlanInstallFunc func(name string, command string, platform string, elevated bool,
	prefer string) (WindowsPlan, error)

// ServiceStateFunc 是 `winhost.service_state` 的接缝。
type ServiceStateFunc func(name string) (state string, exists bool)

type Deps struct {
	Run RunFunc
	// Which `shutil.which`。
	Which    func(name string) string
	Connect  ConnectFunc
	HTTP     HTTPFactory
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
	Kill     func(pid int) error
	// ServiceState `winhost.service_state`。
	ServiceState ServiceStateFunc
	// IsElevated `winservice.is_elevated`。
	IsElevated IsElevatedFunc
	// PlanInstall `winservice.plan_install`。
	PlanInstall PlanInstallFunc
	// ResolveCompose `services.compose.resolve_compose`（`with_file` 是纯函数，用真实现）。
	ResolveCompose func() []string
	Getenv         func(string) string

	DialRaw func(port int, timeoutSeconds float64) (ProtocolBanner, error)

	RunWithEnv RunWithEnvFunc

	EnvOf func() map[string]string

	ComposeDiscovery ComposeDiscovery

	ContainerBackend func() string

	Container *containercli.Backend

	DeepCluster bool
}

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
	if len(missing) > 0 {
		panic("verify: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Connect/HTTP 会把「探不了」当成「端口 CLOSED」、缺 Monotonic/Sleep 超时窗口失效、" +
			"缺 Kill/PidAlive 进程存活判定失真 —— 全是假判据）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 16 }

type PyNetError struct {
	Name string
	Msg  string
}

func (e *PyNetError) Error() string { return e.Name + ": " + e.Msg }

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

func WithFile(base []string, composeFile *string) []string {
	out := append([]string{}, base...)
	if composeFile != nil {
		out = append(out, "-f", *composeFile)
	}
	return out
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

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

func pyStrPtr(value *string) string {
	if value == nil {
		return "None"
	}
	return *value
}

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
