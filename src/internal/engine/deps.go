package engine

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
)

// ── 闸门（默认全关；命名沿用既有家族 `DEPLOYFIX_*_ALLOW_*`）──────────────────
//
// 这一层的三头正是本机事故原型（§10.4 第 55 条）：**真起子进程**（把引擎拉起来）、
// **真探本机端口 / 真连 health**（`socket.bind` 与 `httpx.get`）、**真写盘**
// （`engine.json` / `token` / `engine.pid` / `engine.log`）。
//
// 关着时**进门第一步**就如实回"闸门未开 + 点名环境变量"，一个进程都不起、一次连接都不发、
// 一个字节都不写；**不返回**参考实现里"引擎启动超时 / 端口被占用"那个形状
// （那会让用户以为机器上真的试过了）。
const (
	// EnvAllowSubprocess 闸门：真起子进程（拉起 `engine serve` 子进程）。
	// 与 intake / compose / reuse / envfingerprint / sandbox / tools / verify / k8senv /
	// selfcheck / deps **逐字节相同**（装配守卫里有相等断言）—— 子进程那道闸门全树只有这一个名字。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	// EnvAllowNetwork 闸门：真探本机端口（`_port_free` 的 `socket.bind`）与真连
	// `/api/v1/health` / `/api/v1/protocol`（`httpx.get`）。
	//
	// **本层新增的同类命名**（不与 verify 那道 `DEPLOYFIX_VERIFY_ALLOW_NETWORK` 撞名）：
	// 参考实现这里的探测原语是 `socket.bind` + `httpx`，与 `verify.engine._port_reachable`
	// 的 TCP connect 不是同一个原语（§10.4 第 105/108 条：闸门挂在**生产原语**上）。
	EnvAllowNetwork = "DEPLOYFIX_ENGINE_ALLOW_NETWORK"
	// EnvAllowWrite 闸门：写 `engine.json` / `engine.pid` / `token` / 建 `engine/` 目录。
	// **本层新增的同类命名**（与 `DEPLOYFIX_DEPS_ALLOW_WRITE` / `..._SELFCHECK_ALLOW_WRITE`
	// / `..._PACKAGING_ALLOW_WRITE` 都不同名）。
	EnvAllowWrite = "DEPLOYFIX_ENGINE_ALLOW_WRITE"
)

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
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

// Is 让 `errors.Is(err, ErrSubprocessGateClosed)` 按**闸门名**判等（值类型）。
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

// GatesClosedError 是**业务层进门第一步**交回的 error：它把这一条动作需要的、**关着的**
// 每一道闸门逐条点名（§10.4 第 72/75/108 条：闸门关着**不许**落进"试过了但失败"的形状）。
//
// 为什么要有它（而不是只靠原语各自的 `GateClosedError`）：`start` 的第一个原语是
// `_port_free`，原语被闸门折成 false 之后，用户看到的是**参考实现里"11 个端口全部被占用"**
// 那条文案 —— 那会让用户以为机器上真的试过了（甚至去查 `ss -tlnp`）。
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

// ClosedGates 逐条如实回答"这三道闸门里哪几道关着"（顺序固定：子进程 / 端口 / 写盘）。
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

// requireGates 进门第一步：需要的那几道闸门有一道关着 → **如实回"这一步没做"**。
//
// `needs` 只能是上面三个常量之一；顺序按 `ClosedGates()` 的固定顺序输出（可断言）。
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

// ── 落痕哨兵（生产原语真的碰了几次机器；关着时恒 0）────────────────────────────
//
// 哨兵在**真起进程 / 真发连接 / 真写盘之前** +1 —— 这样"闸门被绕开"这件事
// 在任何平台上都能被断言（不会真的把机器碰一遍才发现）。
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

// ResetSentinels 把三个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
	writeCalls.Store(0)
}

// ── 宿主路径词法（`pathlib.Path / name` / `.name` / `.parent` / `.expanduser()`）──
//
// 单独一条缝的理由：**宿主路径词法全树只有一份**（`internal/hostpath`），而金标里
// 的路径是 **POSIX 形状**（regen 的假件按 `/` 拼）—— 把它做成注入点，金标在 Windows 上
// 重放时不必与 `\` 打架（§10.4 第 123 / 143 条同族：路径既是输入也是期望值时，
// 跨平台比较必须先归一）。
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

// ── 时钟 ────────────────────────────────────────────────────────────────────
//
// 三件事拆不开：`started_at` 的 ISO 形状、等待窗口的**轮询次数**、就绪截止时间。
// 金标里换成假时钟（真 sleep 会把金标跑成分钟级）。
type Clock struct {
	// NowISO `datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")`。
	NowISO func() string
	// Monotonic `time.monotonic`。
	Monotonic func() float64
	// Sleep `time.sleep`。
	Sleep func(seconds float64)
}

// ── 信号 ────────────────────────────────────────────────────────────────────
//
// **Windows 上没有 `signal.SIGTERM` / `signal.SIGKILL`**（v0.31.0 真机实测：
// `DeployFix.exe engine stop` 直接崩在 `AttributeError`，引擎没停、engine.json 还留着）
// —— 参考实现因此用两个包装取"平台上的那个值"（Windows → 0），再由 `_signal_pid`
// 转成 `taskkill`。这里照抄成注入点：金标/验收在**任何平台**上拿到同一组信号值。
type Signals struct {
	// Graceful `getattr(signal, "SIGTERM", 0)`。
	Graceful func() int
	// Force `getattr(signal, "SIGKILL", 0)`。
	Force func() int
	// Send `_signal_pid(pid, sig)`（Windows 走 `winhost.kill_pid`，POSIX 走 `os.kill`）。
	Send func(pid int, sig int)
}

// ── 文件系统 ────────────────────────────────────────────────────────────────

// File 是一次"打开"的句柄（`os.open(...)` 的返回值）。
//
// 只有 `Close`：父进程在 `Popen` 之后**立即关闭**它（不泄漏 fd）—— 这一步的
// 顺序是契约（金标里 `open` / `close` 的次序逐条冻住）。
type File interface {
	// Name 是人类可读的目标（生产 = 路径；`calls` 里记的是它）。
	Name() string
	// Close `os.close(fd)`。
	Close() error
}

// FS 是这一层用到的"读机器 / 写机器"原语。
//
// 读面：`ReadText`；写面：`MkdirAll` / `WriteText` / `WriteFileMode` / `Replace` /
// `Unlink` / `Chmod` / `OpenAppend` / `OpenDevNull`（**生产实现全挂写闸门**）。
//
// `WriteFileMode` 与 `OpenAppend` + `File.Close` 对应参考实现里的 `os.open/write/close`
// 三连（`token` 的 0600 与 `engine.log` 的追加语义都在这一步）。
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
	// Unlink `Path(p).unlink()`（不存在也算成功 —— 参考实现是 `suppress(OSError)`）。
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

// SpawnOptions 是 `Popen(...)` 的三个显式开关（参考实现逐字传的）。
type SpawnOptions struct {
	// StartNewSession `start_new_session=True`：引擎不随客户端壳退出而终止。
	StartNewSession bool
	// CloseFDs `close_fds=True`。
	CloseFDs bool
}

// SpawnFunc 是 `subprocess.Popen(cmd, env=…, stdout=fd, stderr=fd, start_new_session=True,
// close_fds=True)`（**生产实现挂子进程闸门**）。
//
// `env` 是**完整**环境（`dict(os.environ)` 再盖上 `DEPLOYFIX_HOME`）—— 子进程必须与父进程
// 同一个数据目录（token / engine.json 同源）。
type SpawnFunc func(cmd []string, env map[string]string, stdout File, stderr File,
	opts SpawnOptions) (Process, error)

// ── HTTP ────────────────────────────────────────────────────────────────────

// HTTPGetFunc 是 `httpx.get(url, timeout=…, trust_env=False[, headers=…])`。
//
// 返回值 = HTTP 状态码；**连不上一律折成 `(0, err)`**（参考实现里 `httpx.HTTPError` /
// `httpx.InvalidURL` 一律折成 False）。`trust_env=False` 是契约的一半：
// 本机探测不受代理环境影响（AGENTS.md §2：shell 里的 `http_proxy` 会把本机探测带沟里）。
type HTTPGetFunc func(url string, timeoutSeconds float64, trustEnv bool,
	headers map[string]string) (int, error)

// ── 亲手拉起的子进程登记表（对应参考实现的模块级 `_CHILDREN`）────────────────────
//
// `stop()` 必须能认出"这个 pid 是本进程亲手拉起的"—— 只有那样才能正确回收僵尸
// （`os.kill(pid, 0)` 对僵尸依然成功 → 会被误判成"还活着"）。
//
// 它是一条**注入点**（而不是包级全局）：金标要能预置"这个 pid 是我们起的"，
// 而 `Deps` 是值类型 —— 用指针共享，`Start` 与 `Stop` 看到的是同一张表。
type Children struct {
	mu    sync.Mutex
	items map[int]Process
}

// NewChildren 造一张空的登记表（生产装配与金标重放各一份）。
func NewChildren() *Children { return &Children{items: map[int]Process{}} }

// Get `_CHILDREN.get(pid)`（没有 → nil）。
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

// Deps 是这一层的注入面（**23 个注入点** + 1 个纯值字段）。
//
// 规矩（与 `internal/deps` / `internal/selfcheck` / `internal/kb` 一致）：
// **`Require()` 逐项写 `== nil`**（不许装箱进 `any` 再判空，§10.4 第 69 条）；
// **没填 → 那条命令变成假判据 → 当场 panic 点名**。
type Deps struct {
	// Version `deployfix.__version__`（写进 engine.json 的 `version`；Go 侧没有这个
	// 模块级事实源，必须由调用方给 —— 与 `capabilities` / `cli` 同款判据）。
	Version string

	// FS 读/写这台机器（写面生产实现挂写闸门）。
	FS FS
	// Paths 宿主路径词法。
	Paths *Paths
	// Spawn 子进程原语（`subprocess.Popen`；生产实现挂子进程闸门）。
	Spawn SpawnFunc
	// PortFree `_port_free(host, port)`（`socket.bind` 能否成功）。
	PortFree func(host string, port int) bool
	// PortDenied 再绑一次、只回答「**是不是被系统拒绝的**」（v0.56.133）。
	//
	// 它只用来把报错说准，**不参与选端口**：`PortFree=false` 有两个人完全不同的原因 ——
	// 有人占着（`bind` 报 WSAEADDRINUSE），或者这一段被系统保留/策略挡住（WSAEACCES
	// 「访问权限不允许」）。后者在 Windows 上就是 TCP 排除段，用户按 `ss` 一个进程都查不到。
	// 闸门关着时恒 `false`（不碰网络，也就不冒充知道原因）。
	PortDenied func(host string, port int) bool
	// PortRanges 报出系统当前**保留掉**的 TCP 端口段（v0.56.134；Windows 的 TCP 排除段）。
	//
	// 与 PortDenied 的分工：PortDenied 回答「刚才那次绑定是不是被系统拒绝」（一次事实），
	// PortRanges 回答「哪些段根本不会被放行」（一份区间表）。有它才能从「换端口吧」升级成
	// 「换这一个段外的端口」—— 否则用户按提示换到 19100，可能又落在另一个排除段里。
	// 读不到（非 Windows / 闸门关着 / 命令不存在）一律回空表 + nil：**不知道就说不知道**，
	// 此时文案退回 v0.56.133 的措辞。闸门关着时不碰子进程。
	PortRanges func() ([]PortRange, error)
	// HTTPGet `httpx.get`（health / protocol 两条探活）。
	HTTPGet HTTPGetFunc
	// PidAlive `_pid_alive(pid)`（Windows 走 `winhost.pid_alive`，POSIX 走 `os.kill` + `/proc` 僵尸判定）。
	PidAlive func(pid int) bool
	// Cmdline `_cmdline(pid)`（`/proc/<pid>/cmdline`；读不到 → ""）。
	Cmdline func(pid int) string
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
	// AppDir 数据根目录的**默认值**（`deployfix.config.APP_DIR`；`config["home"]` 优先）。
	AppDir func() string
	// BootstrapHome `config.bootstrap_home()`（引擎及其派生的所有路径必须先对齐数据目录）。
	BootstrapHome func()
	// EnsureHiddenConsole `winhost.ensure_hidden_console()`。
	EnsureHiddenConsole func()
	// Warn `logger.warning`（端口顺延**不静默**：每个被占端口记一行）。
	Warn func(text string)
	// CreateApp `web.app.create_app()`（**未迁移**：生产实现如实回错并点名模块）。
	CreateApp func() (any, error)
	// RunApp `uvicorn.run(app, host=host, port=port, log_level="info")`。
	RunApp func(app any, host string, port int) error
	// Children "本进程亲手拉起的引擎"登记表（`_CHILDREN`）。
	Children *Children
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 条：
// 值类型装箱进 `any` 之后永远不等于 nil）。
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

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"；
// 改一个要同步改三处：`Require()`、`assembly_test.go` 的两张表、真机验收 `acceptance/33`）。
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
