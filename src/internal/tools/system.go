package tools

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/models"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/verify"
)

// 落痕哨兵（各层自证，互不掩盖）。
var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产出网原语真的发了几次请求。
func NetworkCalls() int64 { return networkCalls.Load() }

func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
}

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
	Events  EventSink
	Pids    BgRecorder
	Config  map[string]any
	Cancel  <-chan struct{}
}

func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
	toolchainDeps := toolchain.System(toolchain.SystemOptions{GateEnv: getenv})
	verifyDeps := verify.System(verify.SystemOptions{GateEnv: getenv})
	k8senvDeps := k8senv.System(k8senv.SystemOptions{GateEnv: getenv})
	kbDeps := kb.System(kb.SystemOptions{GateEnv: getenv})
	deps := Deps{
		FS:         systemFS{},
		ExpandUser: expandUser,
		Platform:   func() string { return sandbox.AnalyzerSystem().Platform() },
		Runner:     gatedRunner(getenv, opts.Config, opts.Cancel),
		RunText:    gatedRunText(getenv),
		BgLauncher: gatedLauncher(getenv),
		HTTP:       gatedHTTP(getenv),
		Env:        systemEnv,
		Compose:    func(config map[string]any) []string { return composeDeps.ResolveCompose(config) },
		Toolchain: func(config map[string]any) map[string]string {
			table, err := toolchain.ToolchainEnv(toolchainDeps, config)
			if err != nil || table == nil {
				return map[string]string{}
			}
			out := map[string]string{}
			for _, field := range table.Fields() {
				if text, ok := field.Value.(string); ok {
					out[field.Key] = text
				}
			}
			return out
		},
		Now:     func() int64 { return time.Now().Unix() },
		UUID:    randomHex,
		Events:  opts.Events,
		Pids:    opts.Pids,
		GateEnv: getenv,
		Verify:  verifyAdapter{deps: verifyDeps},
		ClusterPlan: func(config map[string]any) (k8senv.Plan, error) {
			return k8senv.ClusterPlan(k8senvDeps, config)
		},
		ResolveTool: func(key string, root *string, config map[string]any) (*toolchain.Plan, error) {
			return toolchain.Resolve(toolchainDeps, key, root, config, toolchain.ResolveOptions{})
		},
		GetKB: func(config map[string]any) (KBSearcher, error) {
			return kb.NewKnowledgeBase(kbDeps, config)
		},
		ProjectIssues: func(repo string, rawError string, topK int) ([]*kb.Issue, error) {
			return kb.SearchProjectIssues(kbDeps, repo, rawError, topK, nil)
		},
	}
	return deps.Require()
}

type verifyAdapter struct {
	deps verify.Deps
}

func (a verifyAdapter) Compose(root string, targets []models.HealthTarget, cfg map[string]any,
	composeFile *string, ensure bool) (bool, []string, error) {
	return verify.VerifyCompose(a.deps, root, targets, cfg, composeFile, ensure)
}

func (a verifyAdapter) Dockerfile(root string, dockerfile *string,
	ensure bool) (bool, []string, error) {
	return verify.VerifyDockerfile(a.deps, root, dockerfile, ensure)
}

func (a verifyAdapter) Script(targets []models.HealthTarget) (bool, []string, error) {
	return verify.VerifyScript(a.deps, targets)
}

func (a verifyAdapter) ExecutedScript(targets []models.HealthTarget,
	scriptPath string, stdout string) (bool, []string, error) {
	return verify.VerifyExecutedScript(a.deps, targets, scriptPath, stdout)
}

func (a verifyAdapter) Local(targets []models.HealthTarget, hint string,
	bgPids []int) (bool, []string, error) {
	return verify.VerifyLocal(a.deps, targets, hint, bgPids)
}

func (a verifyAdapter) Services(targets []models.HealthTarget) (bool, []string, error) {
	return verify.VerifyServices(a.deps, targets)
}

func (a verifyAdapter) K8s(targets []models.HealthTarget) (bool, []string, error) {
	return verify.VerifyK8s(a.deps, targets)
}

func (a verifyAdapter) Helm(targets []models.HealthTarget) (bool, []string, error) {
	return verify.VerifyHelm(a.deps, targets)
}

func (a verifyAdapter) WaitK8sPods(app string, namespace string,
	timeoutS float64) (bool, []string, error) {
	return verify.WaitK8sPods(a.deps, app, &namespace, timeoutS, 5.0)
}

func (a verifyAdapter) WaitPortReady(port int, timeoutS float64) (bool, []string, error) {
	return verify.WaitPortReady(a.deps, port, "127.0.0.1", timeoutS, 3.0)
}

func (a verifyAdapter) PortOpen(port int) (bool, error) {
	return verify.PortReachable(a.deps, port, "127.0.0.1", 2.0)
}

func (a verifyAdapter) K8sEvents(namespace string) (bool, []string, error) {
	return verify.K8sEvents(a.deps, namespace)
}

func gatedRunner(getenv func(string) string, config map[string]any, cancel <-chan struct{}) RunFunc {
	return func(argv []string, cwd string, env map[string]string, timeoutSeconds int,
		onLine func(string)) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		options := proc.Options{Dir: cwd, Env: envPairs(env)}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		idle := commandIdleTimeout(config)
		result, err := proc.RunStreaming(argv, proc.StreamOptions{
			Options: options, OnLine: onLine, IdleTimeout: idle, Cancel: cancel})
		if err != nil {
			if isProcTimeout(err) {
				return nil, ErrRunTimeout
			}
			if errors.Is(err, proc.ErrIdle) {
				partial := ""
				if result != nil {
					partial = result.Stdout
				}
				return nil, IdleCutError{Seconds: int(idle / time.Second), Output: partial}
			}
			if errors.Is(err, proc.ErrCancelled) {
				// 被停止按钮砍掉：部分输出照样带上去，并让上层能认出来是「人叫停的」。
				partial := ""
				if result != nil {
					partial = result.Stdout
				}
				return nil, CancelCutError{Output: partial}
			}
			if os.IsNotExist(err) || errors.Is(err, exec.ErrNotFound) {
				return nil, ExecutableNotFoundError{Path: firstOf(argv)}
			}
			return nil, err
		}
		return &RunResult{Code: result.ReturnCode, Output: result.Stdout, Stderr: result.Stderr, DrainCut: result.DrainCut}, nil
	}
}

const defaultCommandIdleSeconds = 180

func commandIdleTimeout(config map[string]any) time.Duration {
	seconds := configInt(config, "agent", "command_idle_timeout_s", defaultCommandIdleSeconds)
	if seconds <= 0 {
		return 0
	}
	if seconds > 7200 {
		seconds = 7200
	}
	return time.Duration(seconds) * time.Second
}

func gatedRunText(getenv func(string) string) RunTextFunc {
	return func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		options := proc.Options{Dir: cwd}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		result, err := proc.RunText(argv, options)
		if err != nil {
			if isProcTimeout(err) {
				return nil, ErrRunTimeout
			}
			if os.IsNotExist(err) || errors.Is(err, exec.ErrNotFound) {
				return nil, ExecutableNotFoundError{Path: firstOf(argv)}
			}
			return nil, err
		}
		return &RunResult{Code: result.ReturnCode, Output: result.Stdout + result.Stderr,
			Stderr: result.Stderr}, nil
	}
}

// gatedLauncher 生产后台启动原语（同一道子进程闸门）。
func gatedLauncher(getenv func(string) string) BgLauncherFunc {
	return func(argv []string, cwd string, env map[string]string, logPath string) (int, error) {
		if GateClosedSubprocess(getenv) {
			return 0, ErrSubprocessGateClosed
		}
		handle, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return 0, err
		}
		defer func() { _ = handle.Close() }()
		externalCalls.Add(1)
		child, startErr := proc.Start(argv, proc.Options{Dir: cwd, Env: envPairs(env)}, handle)
		if startErr != nil {
			return 0, startErr
		}
		return child.PID(), nil
	}
}

func gatedHTTP(getenv func(string) string) HTTPFunc {
	return func(req HTTPRequest) (*HTTPResponse, error) {
		if GateClosedNetwork(getenv) {
			return nil, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		client := &http.Client{
			Timeout:   time.Duration(req.TimeoutSeconds * float64(time.Second)),
			Transport: &http.Transport{Proxy: nil, DialContext: loopbackLocalhostDialer()},
		}
		if !req.FollowRedirect {
			client.CheckRedirect = func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}
		}
		method := req.Method
		if method == "" {
			method = http.MethodGet
		}
		method = strings.ToUpper(method)
		var requestBody io.Reader
		if method != http.MethodGet && method != http.MethodHead && len(req.Body) > 0 {
			requestBody = bytes.NewReader(req.Body)
		}
		request, err := http.NewRequest(method, req.URL, requestBody)
		if err != nil {
			return nil, err
		}
		for _, header := range req.Headers {
			request.Header.Set(header[0], header[1])
		}
		response, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer func() { _ = response.Body.Close() }()
		headers := [][2]string{}
		for key, values := range response.Header {
			for _, value := range values {
				headers = append(headers, [2]string{key, value})
			}
		}
		body := []byte{}
		if req.ReadLimit > 0 {
			body, err = io.ReadAll(io.LimitReader(response.Body, int64(req.ReadLimit)+1))
			if err != nil {
				return nil, err
			}
		}
		return &HTTPResponse{Status: response.StatusCode, Headers: headers, Body: body}, nil
	}
}

func loopbackLocalhostDialer() func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err == nil && strings.HasSuffix(strings.ToLower(host), ".localhost") {
			addr = net.JoinHostPort("127.0.0.1", port)
		}
		return dialer.DialContext(ctx, network, addr)
	}
}

// systemFS 是"读写这台机器"的真实现。
type systemFS struct{}

func (systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (systemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// ReadBytes 对应 `Path(p).read_bytes()`（读不到就是 error）。
func (systemFS) ReadBytes(path string) ([]byte, error) { return os.ReadFile(path) }

func (systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), ""), nil
}

// WriteText 对应 `Path(p).write_text(text, encoding="utf-8")`。
func (systemFS) WriteText(path string, text string) error {
	return os.WriteFile(path, []byte(text), 0o644)
}

// MkdirAll 对应 `Path(p).mkdir(parents=True, exist_ok=True)`。
func (systemFS) MkdirAll(path string) error { return os.MkdirAll(path, 0o777) }

// Unlink 对应 `Path(p).unlink()`。
func (systemFS) Unlink(path string) error { return os.Remove(path) }

// Rename 对应 `Path(a).rename(b)`。
func (systemFS) Rename(oldPath string, newPath string) error { return os.Rename(oldPath, newPath) }

func (systemFS) AllFiles(root string, pattern string) []string {
	out := []string{}
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		matched, matchErr := filepath.Match(pattern, entry.Name())
		if matchErr == nil && matched {
			out = append(out, path)
		}
		return nil
	})
	return out
}

func (systemFS) ReadDir(path string) ([]DirEntry, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]DirEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, DirEntry{Name: entry.Name(), IsDir: entry.IsDir()})
	}
	return out, nil
}

func systemEnv() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if index := strings.Index(item, "="); index > 0 {
			out[item[:index]] = item[index+1:]
		}
	}
	return out
}

// expandUser 对应 `Path(p).expanduser()`（拿不到 home 就让 `~` 原样留着，与 Python 同）。
func expandUser(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return hostpath.Str(path)
	}
	return hostpath.ExpandUser(path, home)
}

// envPairs 把有序环境折成 `KEY=VALUE`（`proc.Options.Env` 的形状）。
func envPairs(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

// randomHex 给后台日志的临时名（对应 `uuid4().hex[:6]`）。
func randomHex() string {
	const alphabet = "0123456789abcdef"
	builder := strings.Builder{}
	for index := 0; index < 6; index++ {
		builder.WriteByte(alphabet[rand.Intn(len(alphabet))])
	}
	return builder.String()
}

func isProcTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, proc.ErrTimeout) {
		return true
	}
	text := err.Error()
	return strings.Contains(text, "deadline exceeded") || strings.Contains(text, "timed out")
}
