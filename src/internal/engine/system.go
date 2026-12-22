package engine

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"deployfix/src/internal/config"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/winhost"
)

// 生产装配 —— 把 `Deps` 的 21 个注入点接上**真实现**（照 `internal/deps` /
// `internal/selfcheck` / `internal/kb` 的模式：装配集中在一处 + `Require()` 逐项点名 +
// 两个装配守卫单测）。
//
// `CreateApp` 是**唯一一处由调用方决定**的注入点（`SystemOptions.CreateApp`）：
// 引擎不该 import `internal/web`（那是 App 层），生产装配在 `internal/cli.System` 里给
// `web.Build(...).Handler()`；没给就沿用那条**响亮的**"未迁移"回错（绝不静默起空壳）。
//
// **闸门挂在生产原语上**（§10.4 第 108 条）：
//
//	Spawn                         → DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//	PortFree / HTTPGet            → DEPLOYFIX_ENGINE_ALLOW_NETWORK
//	FS 的写面（MkdirAll/WriteText/WriteFileMode/Replace/Unlink/Chmod/OpenAppend）
//	                              → DEPLOYFIX_ENGINE_ALLOW_WRITE
//
// 关着时原语自己也不许被绕过（第二道保险）：`Spawn` 回 `ErrSubprocessGateClosed`、
// 写面回 `ErrWriteGateClosed`、`PortFree` 回 false、`HTTPGet` 回 `ErrNetworkGateClosed`。
// 落痕哨兵 `ExternalCalls()` / `NetworkCalls()` / `WriteCalls()` 关着时恒 0。

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// Version `deployfix.__version__`（必填 —— 它写进 engine.json 的 `version`）。
	Version string
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
	// AppDir 数据根目录的**默认值**（nil → `config.AppDir`，即 `$DEPLOYFIX_HOME`）。
	// CLI 传调用方已经解析好的家目录，免得模块级常量与真值分叉。
	AppDir func() string
	// CreateApp `web.app.create_app()` 的对位：给出 `Serve` 要跑的 HTTP App。
	//
	// **ni l → 沿用"未迁移"的响亮回错**（`CreateAppNotMigrated`）：那条默认值刻意留着，	// 好让"没给 App 的装配"（单测 / 验收 / 半成品）**响亮**，而不是跑一个空壳起来。
	// 生产装配在 `internal/cli` 的 `System()` 里给：`web.Build(...).Handler()`。
	CreateApp func() (any, error)
	// Children "本进程亲手拉起的引擎"登记表（nil → 新建一张）。
	Children *Children
}

// System 是**生产用**的 `Deps`（21 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	appDir := opts.AppDir
	if appDir == nil {
		appDir = func() string { return config.AppDir }
	}
	children := opts.Children
	if children == nil {
		children = NewChildren()
	}
	// `CreateApp`：调用方给了就用它（生产 = `internal/cli` 给的
	// `web.Build(...).Handler()`）；**没给就还是那条响亮回错**（绝不静默起一个空壳）。
	createApp := opts.CreateApp
	if createApp == nil {
		createApp = func() (any, error) {
			return nil, fmt.Errorf("%s：%s", CreateAppNotMigrated,
				"装配处没有给 `SystemOptions.CreateApp`（生产装配见 `internal/cli.System`："+
					"`web.Build(...).Handler()`；UI 静态文件在 `internal/webstatic`）")
		}
	}
	return Deps{
		Version: opts.Version,
		FS:      systemFS{getenv: getenv},
		Paths: &Paths{
			Join:       func(base string, part string) string { return hostpath.Join(base, part) },
			JoinAll:    func(parts ...string) string { return hostpath.Join(parts[0], parts[1:]...) },
			Parent:     hostpath.Parent,
			Name:       hostpath.Name,
			ExpandUser: func(path string) string { return hostpath.ExpandUser(path, homeDir()) },
		},
		Spawn:      gatedSpawn(getenv),
		PortFree:   gatedPortFree(getenv),
		PortDenied: gatedPortDenied(getenv),
		PortRanges: gatedPortRanges(getenv),
		HTTPGet:    gatedHTTPGet(getenv),
		PidAlive:   pidAlive,
		Cmdline:    cmdlineOf,
		Signals: &Signals{
			Graceful: gracefulSignal,
			Force:    forceSignal,
			Send:     sendSignal,
		},
		TokenHex:   tokenHex,
		Clock:      &Clock{NowISO: nowISO, Monotonic: monotonic, Sleep: sleepSeconds},
		Environ:    environMap,
		Executable: executablePath,
		Frozen:     func() bool { return true },
		AppDir:     appDir,
		BootstrapHome: func() {
			// 数据目录的落地**也是一次写盘**（`config.BootstrapHome` 会 `MkdirAll` + `Setenv`），
			// 所以它归写闸门；关着时如实不做 —— `Start` / `Serve` 的进门第一步随后一定会
			// 被同一道闸门拦住（不留下"只建了目录什么都没做"的半状态）。
			if GateClosedWrite(getenv) {
				return
			}
			writeCalls.Add(1)
			config.BootstrapHome(nil)
		},
		EnsureHiddenConsole: func() { winhost.EnsureHiddenConsole(winhost.System()) },
		Warn:                warnStderr,
		CreateApp:           createApp,
		RunApp:              runApp,
		Children:            children,
		GateEnv:             getenv,
	}.Require()
}

// ── 生产原语 ────────────────────────────────────────────────────────────────

// gatedSpawn 生产子进程原语：**闸门挂在它身上**（关着时一个进程都不起）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`）——
// 容错解码 + 隐藏控制台 + 超时 + 杀子进程只有那一处实现。
func gatedSpawn(getenv func(string) string) SpawnFunc {
	return func(cmd []string, env map[string]string, stdout File, stderr File,
		opts SpawnOptions) (Process, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(cmd) == 0 {
			return nil, fmt.Errorf("engine: 空 argv")
		}
		writer, ok := stdout.(io.Writer)
		if !ok {
			return nil, fmt.Errorf("engine: stdout 句柄不可写（%T）", stdout)
		}
		externalCalls.Add(1)
		child, err := proc.Start(cmd, proc.Options{Env: envSlice(env), ShowWindow: false}, writer)
		if err != nil {
			return nil, err
		}
		return &childProcess{child: child, pid: child.PID()}, nil
	}
}

// gatedPortFree 生产端口探测原语（**闸门挂在它身上**）。
func gatedPortFree(getenv func(string) string) func(string, int) bool {
	return func(host string, port int) bool {
		if GateClosedNetwork(getenv) {
			return false
		}
		networkCalls.Add(1)
		address := net.JoinHostPort(host, strconv.Itoa(port))
		listener, err := net.Listen("tcp", address)
		if err != nil {
			return false
		}
		_ = listener.Close()
		return true
	}
}

// gatedPortDenied 生产「这次绑定失败是不是被系统拒绝」原语（**闸门挂在它身上**）。
//
// 与 `gatedPortFree` 同一道网络闸门：闸门关着 ⇒ 恒 `false`（不碰网络，也不冒充知道原因）。
// 只在**已经失败**的报错路径上被调用一次，代价是几微秒。
//
// 判据只看错误码，不去读系统的排除段表：`bind` 报 WSAEACCES / EACCES / EPERM ⇒ 是策略拒绝，
// 而「有人占着」报的是 WSAEADDRINUSE —— 两者在用户眼里长得一样，但**修法完全不同**
// （一个去停进程，一个换端口），所以必须分开说。
func gatedPortDenied(getenv func(string) string) func(string, int) bool {
	return func(host string, port int) bool {
		if GateClosedNetwork(getenv) {
			return false
		}
		networkCalls.Add(1)
		listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			_ = listener.Close()
			return false
		}
		return accessDenied(err)
	}
}

// gatedPortRanges 生产「系统保留掉的那几段 TCP 端口」原语（**闸门挂在它身上**）。
//
// 只在已经问出「是系统拒绝」之后才被调用，用来把「换端口吧」说成「换到这一段之外」。
// 闸门关着 ⇒ 空表 + nil（不跑子进程，也就不冒充知道）；非 Windows ⇒ 空表 + nil。
// 失败也回 nil error 之外的空表？**不**：读不出来就如实回错误，让调用方退回上一版措辞，
// 而不是拿着半张表说「这些段都保留着」。
func gatedPortRanges(getenv func(string) string) func() ([]PortRange, error) {
	return func() ([]PortRange, error) {
		if GateClosedNetwork(getenv) {
			return nil, nil
		}
		networkCalls.Add(1)
		return excludedTCPRanges()
	}
}

// accessDenied 认出「系统不让绑」这一类错误（各平台的拒绝码不同，见 portdenied_*.go）。
func accessDenied(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errnoAccessDenied(errno)
}

// gatedHTTPGet 生产 HTTP 探测原语（**闸门挂在它身上**）。
//
// `trustEnv=false` → `Transport.Proxy = nil`（httpx 的 `trust_env=False` 同义：
// 不受 `http_proxy` / `HTTP_PROXY` 影响 —— AGENTS.md §2 实测过这条会把本机探测带沟里）。
func gatedHTTPGet(getenv func(string) string) HTTPGetFunc {
	return func(url string, timeoutSeconds float64, trustEnv bool,
		headers map[string]string) (int, error) {
		if GateClosedNetwork(getenv) {
			return 0, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		request, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return 0, err
		}
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		client := &http.Client{Timeout: time.Duration(timeoutSeconds * float64(time.Second))}
		if !trustEnv {
			client.Transport = &http.Transport{}
		}
		response, err := client.Do(request)
		if err != nil {
			return 0, err
		}
		defer func() { _ = response.Body.Close() }()
		_, _ = io.Copy(io.Discard, response.Body)
		return response.StatusCode, nil
	}
}

// systemFS 生产文件系统原语（读面照 `Path.*`；**写面全挂写闸门**）。
type systemFS struct {
	getenv func(string) string
}

func (f systemFS) MkdirAll(path string) error {
	if path == "" {
		return nil
	}
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(path, 0o755)
}

func (f systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return proc.DecodeUTF8Replace(data), nil
}

func (f systemFS) WriteText(path string, text string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, []byte(text), 0o644)
}

func (f systemFS) WriteFileMode(path string, text string, mode uint32) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	handle, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, os.FileMode(mode))
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	_, err = handle.WriteString(text)
	return err
}

func (f systemFS) Replace(oldPath string, newPath string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Rename(oldPath, newPath)
}

func (f systemFS) Unlink(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (f systemFS) Chmod(path string, mode uint32) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Chmod(path, os.FileMode(mode))
}

func (f systemFS) OpenAppend(path string, mode uint32) (File, error) {
	if GateClosedWrite(f.getenv) {
		return nil, ErrWriteGateClosed
	}
	writeCalls.Add(1)
	handle, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, os.FileMode(mode))
	if err != nil {
		return nil, err
	}
	return osFile{file: handle}, nil
}

// OpenDevNull 打开 `os.devnull`：**不挂写闸门**（它不写盘，只是"把子进程输出丢掉"的
// `log=False` 分支），也不进落痕哨兵。挂在参考实现里那一步的**语义**上，而不是字面动作上。
func (f systemFS) OpenDevNull() (File, error) {
	handle, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	return osFile{file: handle}, nil
}

// osFile 是生产侧的文件句柄（`*os.File` 的薄包装：既能 Close，也能当 `io.Writer` 交给子进程）。
type osFile struct {
	file *os.File
}

func (f osFile) Name() string { return f.file.Name() }

func (f osFile) Close() error { return f.file.Close() }

// Write 让句柄能满足 `io.Writer`（`proc.Start` 的 stdout 目标）。
func (f osFile) Write(data []byte) (int, error) { return f.file.Write(data) }

// childProcess 是生产侧的 `Process`（`internal/proc.Child` + 平台信号）。
type childProcess struct {
	child *proc.Child
	pid   int
}

func (p *childProcess) PID() int { return p.pid }

func (p *childProcess) Poll() (int, bool) { return p.child.Poll() }

// Terminate `Popen.terminate()`（POSIX = SIGTERM；Windows = taskkill，见 `platform_windows.go`）。
func (p *childProcess) Terminate() error {
	sendSignal(p.pid, gracefulSignal())
	return nil
}

// Kill `Popen.kill()`（POSIX = SIGKILL；Windows 同上）。
func (p *childProcess) Kill() error {
	sendSignal(p.pid, forceSignal())
	return nil
}

// Wait `Popen.wait(timeout=…)`：超时返回 `ErrProcessTimeout`（`internal/proc.Child.Wait()`
// 无超时，所以这里按 `Poll` 轮询 —— 只有生产原语用真钟）。
func (p *childProcess) Wait(timeoutSeconds float64) error {
	deadline := time.Now().Add(time.Duration(timeoutSeconds * float64(time.Second)))
	for {
		if _, exited := p.child.Poll(); exited {
			return nil
		}
		if !time.Now().Before(deadline) {
			return ErrProcessTimeout
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// runApp `uvicorn.run(app, host=host, port=port, log_level="info")`。
func runApp(app any, host string, port int) error {
	handler, ok := app.(http.Handler)
	if !ok {
		return fmt.Errorf("engine: RunApp 需要一个 http.Handler，拿到 %T", app)
	}
	server := &http.Server{
		Addr:              net.JoinHostPort(host, strconv.Itoa(port)),
		Handler:           handler,
		ReadHeaderTimeout: 30 * time.Second,
	}
	return server.ListenAndServe()
}

// ── 小的生产助手 ─────────────────────────────────────────────────────────────

func tokenHex(nbytes int) string {
	buffer := make([]byte, nbytes)
	if _, err := rand.Read(buffer); err != nil {
		panic("engine: 生成 token 失败：" + err.Error())
	}
	return hex.EncodeToString(buffer)
}

func nowISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05") + "Z"
}

func monotonic() float64 { return float64(time.Now().UnixNano()) / 1e9 }

func sleepSeconds(seconds float64) {
	if seconds <= 0 {
		return
	}
	time.Sleep(time.Duration(seconds * float64(time.Second)))
}

func environMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		key, value, found := strings.Cut(item, "=")
		if !found {
			continue
		}
		out[key] = value
	}
	return out
}

func executablePath() string {
	path, err := os.Executable()
	if err != nil || path == "" {
		return "deployfix"
	}
	return path
}

func homeDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

// warnStderr `logger.warning` 的对位：**端口顺延不静默**（每个被占端口一行）。
func warnStderr(text string) {
	fmt.Fprintln(os.Stderr, "WARNING deployfix.engine: "+text)
}

// envSlice 把环境表折成 `proc.Options.Env` 要的 `KEY=VALUE` 列表（**排序**是刻意的：
// map 无序，而"子进程环境"这件事不该因为 Go 的哈希顺序而看起来不同）。
func envSlice(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+env[key])
	}
	return out
}
