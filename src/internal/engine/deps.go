package engine

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

const (
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	EnvAllowNetwork    = "DEPLOYFIX_ENGINE_ALLOW_NETWORK"
	EnvAllowWrite      = "DEPLOYFIX_ENGINE_ALLOW_WRITE"
)

func GateNote(env string) string {
	return fmt.Sprintf(GateNoteTemplate, env)
}

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

func (e GateClosedError) Is(target error) bool {
	switch other := target.(type) {
	case GateClosedError:
		return other.Env == e.Env
	case *GateClosedError:
		return other != nil && other.Env == e.Env
	}
	return false
}

// 三个单例（生产原语用；`errors.Is` 按闸门名判等）。
var (
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "拉起引擎子进程"}
	ErrNetworkGateClosed    = GateClosedError{Env: EnvAllowNetwork, What: "探测端口 / 连接引擎"}
	ErrWriteGateClosed      = GateClosedError{Env: EnvAllowWrite, What: "写引擎目录"}
)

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
	if GateClosedSubprocess(d.GateEnv) {
		out = append(out, EnvAllowSubprocess)
	}
	if GateClosedNetwork(d.GateEnv) {
		out = append(out, EnvAllowNetwork)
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

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedNetwork 如实回答"端口/连接闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowWrite)
}

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产网络原语真的探了几次端口 / 发了几次 HTTP。
func NetworkCalls() int64 { return networkCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（含建目录）。
func WriteCalls() int64 { return writeCalls.Load() }

func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
	writeCalls.Store(0)
}

type Paths struct {
	// Join `base / part`（`pathlib` 的 `/` 运算符）。
	Join func(base string, part string) string
	// JoinAll 多个部件的拼接（`a / b / c`）。
	JoinAll func(parts ...string) string
	// Parent `path.parent`。
	Parent func(path string) string
	// Name `path.name`。
	Name func(path string) string
	// ExpandUser `Path(p).expanduser()`。
	ExpandUser func(path string) string
}

type Clock struct {
	// NowISO `datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")`。
	NowISO func() string
	// Monotonic `time.monotonic`。
	Monotonic func() float64
	// Sleep `time.sleep`。
	Sleep func(seconds float64)
}

type Signals struct {
	// Graceful `getattr(signal, "SIGTERM", 0)`。
	Graceful func() int
	// Force `getattr(signal, "SIGKILL", 0)`。
	Force func() int
	// Send `_signal_pid(pid, sig)`（Windows 走 `winhost.kill_pid`，POSIX 走 `os.kill`）。
	Send func(pid int, sig int)
}

// ── 文件系统 ────────────────────────────────────────────────────────────────

type File interface {
	// Name 是人类可读的目标（生产 = 路径；`calls` 里记的是它）。
	Name() string
	// Close `os.close(fd)`。
	Close() error
}

type FS interface {
	// MkdirAll `Path(p).mkdir(parents=True, exist_ok=True)`。
	MkdirAll(path string) error
	// ReadText `Path(p).read_text(encoding="utf-8", errors=...)`。
	ReadText(path string) (string, error)
	// WriteText `Path(p).write_text(text, encoding="utf-8")`。
	WriteText(path string, text string) error
	// WriteFileMode `os.open(p, O_WRONLY|O_CREAT|O_TRUNC, mode)` + write + close。
	WriteFileMode(path string, text string, mode uint32) error
	// Replace `tmp.replace(path)`（原子改名）。
	Replace(oldPath string, newPath string) error
	Unlink(path string) error
	// Chmod `os.chmod(p, mode)`。
	Chmod(path string, mode uint32) error
	// OpenAppend `os.open(p, O_WRONLY|O_CREAT|O_APPEND, mode)`。
	OpenAppend(path string, mode uint32) (File, error)
	// OpenDevNull `os.open(os.devnull, O_WRONLY)`。
	OpenDevNull() (File, error)
}

// ── 子进程 ──────────────────────────────────────────────────────────────────

// Process 是一次"后台启动"（`subprocess.Popen`）的句柄。
type Process interface {
	// PID `proc.pid`。
	PID() int
	// Poll `proc.poll()`：`(退出码, 是否已退出)`。
	Poll() (int, bool)
	// Terminate `proc.terminate()`。
	Terminate() error
	// Kill `proc.kill()`。
	Kill() error
	// Wait `proc.wait(timeout=…)`：超时返回 `ErrProcessTimeout`。
	Wait(timeoutSeconds float64) error
}

// ErrProcessTimeout 对应 `subprocess.TimeoutExpired`。
var ErrProcessTimeout = errors.New("进程等待超时")

type SpawnOptions struct {
	// StartNewSession `start_new_session=True`：引擎不随客户端壳退出而终止。
	StartNewSession bool
	// CloseFDs `close_fds=True`。
	CloseFDs bool
}

type SpawnFunc func(cmd []string, env map[string]string, stdout File, stderr File,
	opts SpawnOptions) (Process, error)

// ── HTTP ────────────────────────────────────────────────────────────────────

type HTTPGetFunc func(url string, timeoutSeconds float64, trustEnv bool,
	headers map[string]string) (int, error)

type Children struct {
	mu    sync.Mutex
	items map[int]Process
}

func NewChildren() *Children { return &Children{items: map[int]Process{}} }

func (c *Children) Get(pid int) Process {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.items[pid]
}

// Put `_CHILDREN[pid] = proc`。
func (c *Children) Put(pid int, proc Process) {
	if c == nil || proc == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = map[int]Process{}
	}
	c.items[pid] = proc
}

// Pop `_CHILDREN.pop(pid, None)`。
func (c *Children) Pop(pid int) Process {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	proc := c.items[pid]
	delete(c.items, pid)
	return proc
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

type Deps struct {
	Version string

	// FS 读/写这台机器（写面生产实现挂写闸门）。
	FS FS
	// Paths 宿主路径词法。
	Paths *Paths
	// Spawn 子进程原语（`subprocess.Popen`；生产实现挂子进程闸门）。
	Spawn SpawnFunc
	// PortFree `_port_free(host, port)`（`socket.bind` 能否成功）。
	PortFree   func(host string, port int) bool
	PortDenied func(host string, port int) bool
	PortRanges func() ([]PortRange, error)
	// HTTPGet `httpx.get`（health / protocol 两条探活）。
	HTTPGet HTTPGetFunc
	// PidAlive `_pid_alive(pid)`（Windows 走 `winhost.pid_alive`，POSIX 走 `os.kill` + `/proc` 僵尸判定）。
	PidAlive func(pid int) bool
	Cmdline  func(pid int) string
	// Signals 优雅停 / 强制停的信号值 + 发送原语。
	Signals *Signals
	// TokenHex `secrets.token_hex(16)`。
	TokenHex func(nbytes int) string
	// Clock 时钟三件事（ISO / monotonic / sleep）。
	Clock *Clock
	// Environ `dict(os.environ)`（子进程环境的基底）。
	Environ func() map[string]string
	// Executable `sys.executable`。
	Executable func() string
	// Frozen `getattr(sys, "frozen", False)`（决定"再用自己"的 argv 形状）。
	Frozen func() bool
	AppDir func() string
	// BootstrapHome `config.bootstrap_home()`（引擎及其派生的所有路径必须先对齐数据目录）。
	BootstrapHome func()
	// EnsureHiddenConsole `winhost.ensure_hidden_console()`。
	EnsureHiddenConsole func()
	Warn                func(text string)
	CreateApp           func() (any, error)
	// RunApp `uvicorn.run(app, host=host, port=port, log_level="info")`。
	RunApp   func(app any, host string, port int) error
	Children *Children
	GateEnv  func(string) string
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.FS == nil, "FS")
	add(d.Paths == nil, "Paths")
	add(d.Spawn == nil, "Spawn")
	add(d.PortFree == nil, "PortFree")
	add(d.PortDenied == nil, "PortDenied")
	add(d.PortRanges == nil, "PortRanges")
	add(d.HTTPGet == nil, "HTTPGet")
	add(d.PidAlive == nil, "PidAlive")
	add(d.Cmdline == nil, "Cmdline")
	add(d.Signals == nil, "Signals")
	add(d.TokenHex == nil, "TokenHex")
	add(d.Clock == nil, "Clock")
	add(d.Environ == nil, "Environ")
	add(d.Executable == nil, "Executable")
	add(d.Frozen == nil, "Frozen")
	add(d.AppDir == nil, "AppDir")
	add(d.BootstrapHome == nil, "BootstrapHome")
	add(d.EnsureHiddenConsole == nil, "EnsureHiddenConsole")
	add(d.Warn == nil, "Warn")
	add(d.CreateApp == nil, "CreateApp")
	add(d.RunApp == nil, "RunApp")
	add(d.Children == nil, "Children")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("engine: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 FS 连 engine.json 在不在都判不出来、缺 Spawn 引擎永远起不来、" +
			"缺 PortFree 会把占用端口当成空闲、缺 PidAlive 会把活着的引擎判成死的（反之亦然）、" +
			"缺 GateEnv 闸门判定失效 —— 全是假结论）")
	}
	return d
}

func InjectionPointCount() int { return 23 }

// ── 小工具 ──────────────────────────────────────────────────────────────────

// isGateClosed 认出"闸门关着"这一类错误。
func isGateClosed(err error) bool {
	if err == nil {
		return false
	}
	var typed GateClosedError
	return errors.As(err, &typed)
}
