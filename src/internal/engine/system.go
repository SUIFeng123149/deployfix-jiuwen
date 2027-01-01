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

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	Version   string
	GateEnv   func(string) string
	AppDir    func() string
	CreateApp func() (any, error)
	Children  *Children
}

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

func (p *childProcess) Terminate() error {
	sendSignal(p.pid, gracefulSignal())
	return nil
}

// Kill `Popen.kill()`（POSIX = SIGKILL；Windows 同上）。
func (p *childProcess) Kill() error {
	sendSignal(p.pid, forceSignal())
	return nil
}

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

func warnStderr(text string) {
	fmt.Fprintln(os.Stderr, "WARNING deployfix.engine: "+text)
}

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
