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

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产出网原语真的发了几次请求 / 建了几次连接 / 取了几次端口。
func NetworkCalls() int64 { return networkCalls.Load() }

func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
}

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
}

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
		DialRaw:  gatedProtocolProbe(getenv),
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
		IsElevated: func() (bool, bool) {
			return winservice.IsElevated(winserviceDeps(getenv))
		},
		PlanInstall: PlanInstall(getenv),
		ResolveCompose: func() []string {
			return composeDeps.ResolveCompose(nil)
		},
		RunWithEnv: gatedRunWithEnv(getenv),
		EnvOf:      func() map[string]string { return environMap(os.Environ()) },
		ComposeDiscovery: func(primary string) compose.Project {
			return compose.SystemDiscover(primary)
		},
		ContainerBackend: func() string {
			return containercli.Resolve(composeDeps).Name
		},
		Getenv:      getenv,
		DeepCluster: true,
	}
	return deps.Require()
}

// Which 是 `shutil.which` 的真实现（只读 PATH；与 compose 用同一个 `shellenv.LookPath`）。
func Which(name string) string { return shellenv.LookPath(name) }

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

func executableMissing(err error) bool {
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	var execErr *exec.Error
	return errors.As(err, &execErr)
}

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

func gatedProtocolProbe(getenv func(string) string) func(port int, timeoutSeconds float64) (ProtocolBanner, error) {
	return func(port int, timeoutSeconds float64) (ProtocolBanner, error) {
		if GateClosedNetwork(getenv) {
			return ProtocolBanner{}, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		if timeoutSeconds <= 0 {
			timeoutSeconds = 3.0
		}
		timeout := time.Duration(timeoutSeconds * float64(time.Second))
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), timeout)
		if err != nil {
			return ProtocolBanner{}, &PyNetError{Name: connectErrorName(err), Msg: err.Error()}
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(timeout))
		// No Host header on purpose: Redis answers a bare `GET / HTTP/1.0` with
		// an -ERR line, while a Host-bearing request is silently dropped.
		_, _ = conn.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
		buf := make([]byte, 48)
		n, readErr := conn.Read(buf)
		if n <= 0 {
			if readErr == nil {
				readErr = errors.New("对端没有回话")
			}
			return ProtocolBanner{}, &PyNetError{Name: connectErrorName(readErr), Msg: readErr.Error()}
		}
		return ProtocolBanner{Responded: true, Banner: printableBanner(buf[:n])}, nil
	}
}

func printableBanner(raw []byte) string {
	var b strings.Builder
	for _, c := range raw {
		switch {
		case c == '\r' || c == '\n' || c == '\t':
			b.WriteByte(' ')
		case c >= 0x20 && c < 0x7f:
			b.WriteByte(c)
		default:
			b.WriteString(".")
		}
	}
	text := strings.TrimSpace(b.String())
	if runes := []rune(text); len(runes) > 48 {
		text = string(runes[:48])
	}
	return text
}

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

func systemKill(pid int) error {
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return process.Signal(syscall.Signal(0))
}
