package verify

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/containercli"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/winhost"
	"deployfix/src/internal/winservice"
)

// 生产装配 —— 把 `Deps` 的 15 个注入点接上**真实现**（照 `internal/intake` /
// `internal/sandbox` / `internal/tools` 的模式：装配集中在一处 + `Require()` 逐项点名 +
// 两个守卫单测）。
//
// **闸门挂在生产原语上**（§10.4 第 108 条）：
//
//	Run                             → DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（关着时一个进程都不起）
//	Connect / HTTP / FreePort       → DEPLOYFIX_VERIFY_ALLOW_NETWORK   （关着时一次连接都不发）
//
// 关着时处理器如实回"命令未执行（闸门未开）" / "网络探测未执行（闸门未开）" ——
// **不返回**参考实现里"试过了都失败"那个形状（"端口 CLOSED" 会让用户以为服务真的没起来）。
//
// 落痕哨兵 `ExternalCalls()` / `NetworkCalls()` 只在**真起进程 / 真出网**时 +1。

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产出网原语真的发了几次请求 / 建了几次连接 / 取了几次端口。
func NetworkCalls() int64 { return networkCalls.Load() }

// ResetSentinels 把两个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
}

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
}

// System 是**生产用**的 `Deps`（15 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	winhostDeps := winhost.System()
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
	deps := Deps{
		Run:      gatedRun(getenv),
		Which:    Which,
		Connect:  gatedConnect(getenv),
		HTTP:     gatedHTTPFactory(getenv),
		FreePort: gatedFreePort(getenv),
		Sleep:    func(seconds float64) { time.Sleep(time.Duration(seconds * float64(time.Second))) },
		Monotonic: func() float64 {
			return float64(time.Now().UnixNano()) / 1e9
		},
		IsDir: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		},
		NativeWindows: func() bool { return winhost.NativeWindows(winhostDeps) },
		PidAlive:      func(pid int) bool { return winhost.PidAlive(winhostDeps, pid) },
		Kill:          systemKill,
		ServiceState: func(name string) (string, bool) {
			result := winhost.ServiceState(winhostDeps, name)
			return result.State, result.Exists
		},
		// `winservice.is_elevated()` 的 token 检查**已迁**（P4 第六块）：
		// Windows 上真的问进程 token 的 `TokenElevation`（`internal/winservice/elevated_windows.go`
		// 走 `x/sys/windows`）；非 Windows 上如实回"不知道"（`(false, false)`，
		// 与 Python 在非 Windows 上的 `None` 同形）—— 与参考实现一致：那边
		// 在 Linux 上**根本不 import ctypes**。
		//
		// **订正的那条登记**：P2 第二十一块写的是"token 检查未迁 → 一律按未提权处置"
		// （原登记指向 `§12.20`）。本轮把实现补上 ⇒ 那条登记**订正为已迁**（不是"删掉"：
		// 它解释了为什么这台机器上"未提权"这条分支之前永远是默认档）。
		IsElevated: func() (bool, bool) {
			return winservice.IsElevated(winserviceDeps(getenv))
		},
		PlanInstall: PlanInstall(getenv),
		ResolveCompose: func() []string {
			return composeDeps.ResolveCompose(nil)
		},
		// M2 · A5/A6：三条可空缝在**生产装配**里接上（金标假件不设 ⇒ 逐字节不变）。
		//
		//   - RunWithEnv：带 env 的子进程原语（`proc.Options.Env` 是唯一能把环境传下去的地方）
		//   - EnvOf：真实环境（`os.Environ` 摊成表）
		//   - ComposeDiscovery：compose 工程的只读发现（`compose.SystemDiscover`）
		//
		// 为什么 EnvOf 要摊"整份真实环境"而不是只给 COMPOSE_FILE：`proc.Options.Env` 的
		// nil 语义是"继承父进程"，一旦传表就**不再继承** —— 只给一个键会把 PATH / HOME /
		// DOCKER_HOST 全抹掉，子进程直接起不来。所以 base 必须是完整环境，
		// `COMPOSE_FILE` 只是**在上面加的那一个键**（`compose.Invocation.Env` 的实现就是
		// "先拷 base、再多加一个键"）。
		RunWithEnv: gatedRunWithEnv(getenv),
		EnvOf:      func() map[string]string { return environMap(os.Environ()) },
		ComposeDiscovery: func(primary string) compose.Project {
			return compose.SystemDiscover(primary)
		},
		// P4（M0）/ P4′（M1）：本机容器后端的真实结论（**惰性**：第一次问才探测）。
		//
		// 为什么是惰性而不是在装配期就把 `Container` 填好：`System()` 会在每个会话、
		// 每处 `checker` / `tools` / `deps` 的装配里被调用，装配期多起一次 compose 探测
		// 子进程会破坏「装配本身不碰外部原语」这条纪律（也让金标/验收的落痕哨兵失真）。
		// `containerBackend(deps)` 会在真正要跑容器命令时把名字翻成完整结论
		// （`containercli.BackendFromName`）—— 口径与 `containercli.Resolve` 同一条。
		ContainerBackend: func() string {
			return containercli.Resolve(composeDeps).Name
		},
		Getenv: getenv,
		// 生产恒开：Pod Ready 不等于用户打得开（Service 端点 / Ingress 后端 / 证书）。
		// 金标假件不设这一格 ⇒ 老调用序列不变。
		DeepCluster: true,
	}
	return deps.Require()
}

// Which 是 `shutil.which` 的真实现（只读 PATH；与 compose 用同一个 `shellenv.LookPath`）。
func Which(name string) string { return shellenv.LookPath(name) }

// gatedRun 生产子进程原语：**闸门挂在它身上**（关着时一个进程都不起）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`）——
// 容错解码 + 隐藏控制台 + 超时 + 杀子进程只有那一处实现。
func gatedRun(getenv func(string) string) RunFunc {
	return func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("verify: 空 argv")
		}
		if err := checkRunCWD(cwd); err != nil {
			return nil, err
		}
		externalCalls.Add(1)
		options := proc.Options{Dir: cwd}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		result, err := proc.RunText(argv, options)
		if err != nil {
			if errors.Is(err, proc.ErrTimeout) {
				return nil, ErrRunTimeout
			}
			if executableMissing(err) {
				return nil, ExecutableNotFoundError{Path: argv[0]}
			}
			return nil, err
		}
		return &RunResult{Code: result.ReturnCode, Stdout: result.Stdout,
			Stderr: result.Stderr}, nil
	}
}

// gatedRunWithEnv 是**带环境**的生产子进程原语（M2 · A6）：与 `gatedRun` 同一道闸门、
// 同一个落痕哨兵，唯一差别是 `proc.Options.Env` 多接了一格。
//
// env 为 nil / 空 ⇒ 与 `gatedRun` **完全同义**（`proc.Options.Env` 的 nil 语义就是"继承"）——
// 所以这条原语不会造出"多了一个环境差异"的第二行为。
func gatedRunWithEnv(getenv func(string) string) RunWithEnvFunc {
	return func(argv []string, cwd string, env map[string]string,
		timeoutSeconds int) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("verify: 空 argv")
		}
		if err := checkRunCWD(cwd); err != nil {
			return nil, err
		}
		externalCalls.Add(1)
		options := proc.Options{Dir: cwd, Env: environPairs(env)}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		result, err := proc.RunText(argv, options)
		if err != nil {
			if errors.Is(err, proc.ErrTimeout) {
				return nil, ErrRunTimeout
			}
			if executableMissing(err) {
				return nil, ExecutableNotFoundError{Path: argv[0]}
			}
			return nil, err
		}
		return &RunResult{Code: result.ReturnCode, Stdout: result.Stdout,
			Stderr: result.Stderr}, nil
	}
}

// checkRunCWD distinguishes a missing/invalid working directory from a
// missing executable. Without this preflight, Windows can report the former as
// exec.ErrNotFound when the command itself is also absent, which makes callers
// tell users to install a program that may already be installed.
func checkRunCWD(cwd string) error {
	if cwd == "" {
		return nil
	}
	info, err := os.Stat(cwd)
	if err != nil {
		return &os.PathError{Op: "chdir", Path: cwd, Err: err}
	}
	if !info.IsDir() {
		return &os.PathError{Op: "chdir", Path: cwd, Err: errors.New("不是目录")}
	}
	return nil
}

// environPairs 把 env 表摊成 `KEY=VALUE` 列表（`proc.Options.Env` 的形状）。
//
// **nil 表 → nil 切片**（"继承父进程"），不是空切片：空切片在 `exec.Cmd` 那里是
// "一个环境变量都没有"（连 PATH 都没有），那是另一种行为。
func environPairs(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

// environMap 把 `os.Environ()` 的 `KEY=VALUE` 列表摊成表（`ComposeEnv` 的 base）。
//
// 同名的键以**最后一条**为准（`os.Environ` 里理论上不会重复；万一有，与 `exec` 的行为一致）。
func environMap(environ []string) map[string]string {
	out := make(map[string]string, len(environ))
	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		out[key] = value
	}
	return out
}

// executableMissing 判断「程序本身没装」。
//
// **不能用 `os.IsNotExist`**：`exec.Command` 起不来时交回的是 `*exec.Error`
// （`exec: "docker": executable file not found in $PATH`），而 `os.IsNotExist` 只认
// `*fs.PathError` / `ENOENT` 那一族 —— 对它恒为 false（实测，v0.56.176）。
// 用错判据的后果不是崩溃，是**这条分支永远不成立**：`ExecutableNotFoundError` 在生产路径上
// 从未被造出来过，`checker` 里那条「docker 未安装——跳过（环境限制）」成了死代码。
//
// **反过来也不能把 `os.IsNotExist` 加回来**：它真正认得的是「cwd 不存在」那一档
// （`chdir …: no such file or directory`）—— 那是**项目目录没了**，不是工具没装。
// 两者混成一个，用户会去装一个已经装好的 docker（`TestMissingWorkingDirectoryIsNotAMissingTool`
// 钉着这条）。cwd 不存在就让原错误上抛，调用方按普通错误处理。
//
// 注意：参考实现（`python-reference/.../checker.py:146`）的 `except FileNotFoundError:`
// **两种都吃**（Python 里 cwd 不存在也抛 `FileNotFoundError`）—— 这里比参考实现更准，
// 是有意的差异，登记在 v0.56.176 的 roadmap 行。
func executableMissing(err error) bool {
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	var execErr *exec.Error
	return errors.As(err, &execErr)
}

// gatedConnect 生产 TCP 探测原语（**闸门挂在它身上**）。
func gatedConnect(getenv func(string) string) ConnectFunc {
	return func(host string, port int, timeoutSeconds float64) error {
		if GateClosedNetwork(getenv) {
			return ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		timeout := time.Duration(timeoutSeconds * float64(time.Second))
		connection, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), timeout)
		if err != nil {
			return &PyNetError{Name: connectErrorName(err), Msg: err.Error()}
		}
		_ = connection.Close()
		return nil
	}
}

// connectErrorName 按 `syscall` 错误码映射 Python 的异常类名（未知一律 URLError）。
func connectErrorName(err error) string {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "ConnectionRefusedError"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "TimeoutError"
	}
	if errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return "OSError"
	}
	return "URLError"
}

// gatedHTTPFactory 生产出网原语（**闸门挂在它身上**）。
//
// 三处照参考实现：
//  1. **忽略宿主代理**（`ProxyHandler({})`）—— `http_proxy` 指向未运行的代理时本机探测全失败；
//  2. **跟着默认重定向**（参考实现用的是默认 opener，含 `HTTPRedirectHandler`）；
//  3. **响应码 >= 300 折成 `HTTPError`** —— 这正是 CPython 默认 opener 的行为
//     （`HTTPRedirectHandler.http_error_302` 没有 `location` 时 `return None` →
//     落到 `HTTPDefaultErrorHandler.http_error_default` → 抛 `HTTPError`）。
//     于是 `_http_status` 对 3xx/4xx/5xx **永远**回 `失败: http:HTTPError`
//     （参考实现注释里那句"401/404/3xx 算活"**不是**代码的行为）。
func gatedHTTPFactory(getenv func(string) string) HTTPFactory {
	return func() HTTPDoer {
		client := &http.Client{Transport: &http.Transport{Proxy: nil}}
		return &systemHTTPDoer{getenv: getenv, client: client}
	}
}

type systemHTTPDoer struct {
	getenv func(string) string
	client *http.Client
}

func (d *systemHTTPDoer) Open(url string, timeoutSeconds float64) (int, error) {
	if GateClosedNetwork(d.getenv) {
		return 0, ErrNetworkGateClosed
	}
	networkCalls.Add(1)
	ctx, cancel := context.WithTimeout(context.Background(),
		time.Duration(timeoutSeconds*float64(time.Second)))
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, &PyNetError{Name: "URLError", Msg: err.Error()}
	}
	response, err := d.client.Do(request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return 0, &PyNetError{Name: "TimeoutError", Msg: "timed out"}
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return 0, &PyNetError{Name: "TimeoutError", Msg: err.Error()}
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return 0, &PyNetError{Name: "ConnectionRefusedError", Msg: err.Error()}
		}
		return 0, &PyNetError{Name: "URLError", Msg: err.Error()}
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<16))
		_ = response.Body.Close()
	}()
	if response.StatusCode >= 300 {
		return 0, &PyNetError{Name: "HTTPError", Msg: "HTTP " + strconv.Itoa(response.StatusCode)}
	}
	return response.StatusCode, nil
}

// gatedFreePort 生产"取一个空闲宿主端口"原语（bind 0 → 取号 → 释放；**闸门挂在它身上**）。
func gatedFreePort(getenv func(string) string) FreePortFunc {
	return func() (int, error) {
		if GateClosedNetwork(getenv) {
			return 0, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return 0, err
		}
		defer func() { _ = listener.Close() }()
		address, ok := listener.Addr().(*net.TCPAddr)
		if !ok {
			return 0, errors.New("verify: 取不到空闲端口")
		}
		return address.Port, nil
	}
}

// systemKill 是 POSIX 侧的存活判定（`os.kill(pid, 0)` —— **只发 0 号信号**，
// 不起进程、不出网、不写盘）。Windows 上走 `winhost.PidAlive`，这里不会被调用。
func systemKill(pid int) error {
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return process.Signal(syscall.Signal(0))
}
