package checker

import (
	"io"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyyaml"
	"deployfix/src/internal/verify"
)

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 本层经手的子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 本层自己的出网原语真的发了几次请求（`_http_ok`）。
func NetworkCalls() int64 { return networkCalls.Load() }

// WriteCalls 本层写面真的写了几次盘（清单 / CI 模板）。
func WriteCalls() int64 { return writeCalls.Load() }

func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
	writeCalls.Store(0)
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
	verifyDeps := verify.System(verify.SystemOptions{GateEnv: getenv})
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
	intakeDeps := intake.System(intake.SystemOptions{GateEnv: getenv})
	out := Deps{
		Run:            countedRun(getenv, verifyDeps),
		HTTPOk:         gatedHTTPOk(getenv),
		FS:             systemFS{getenv: getenv},
		SafeLoad:       pyyaml.SafeLoad,
		SafeDump:       deps.DumpYAML,
		FindCompose:    func(root string) *string { return intakeDeps.FindCompose(root) },
		ResolveCompose: func() []string { return composeDeps.ResolveCompose(nil) },
		WithFile:       verify.WithFile,
		ComposeHealthy: verify.ComposeHealthy,
		PortReachable: func(port int) (bool, error) {
			return verify.PortReachable(verifyDeps, port, "127.0.0.1", 3.0)
		},
		SystemdRunning: func() (bool, error) { return verify.SystemdRunning(verifyDeps) },
		ParsePodStates: verify.ParsePodStates,
		MatchPods:      verify.MatchPods,
		VerifyHelm: func(targets []models.HealthTarget) (bool, []string, error) {
			return verify.VerifyHelm(verifyDeps, targets)
		},
		PrepareProject: func(location string, destDir *string) (*models.ProjectProfile, error) {
			return intakeDeps.PrepareProject(location, destDir)
		},
		GateEnv: getenv,
	}
	return out.Require()
}

func countedRun(getenv func(string) string, verifyDeps verify.Deps) verify.RunFunc {
	return func(argv []string, cwd string, timeoutSeconds int) (*verify.RunResult, error) {
		if verify.GateClosedSubprocess(getenv) {
			return nil, verify.ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		return verifyDeps.Run(argv, cwd, timeoutSeconds)
	}
}

func gatedHTTPOk(getenv func(string) string) HTTPOkFunc {
	return func(port int, path string, expect *int) (int, error) {
		if GateClosedNetwork(getenv) {
			return -1, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		return httpStatus(port, path), nil
	}
}

func httpStatus(port int, path string) int {
	if path == "" {
		path = "/"
	}
	url := "http://127.0.0.1:" + strconv.Itoa(port) + path
	client := &http.Client{
		Timeout:   time.Duration(TimeoutHTTP * float64(time.Second)),
		Transport: &http.Transport{Proxy: nil},
	}
	response, err := client.Get(url)
	if err != nil {
		return -1
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode
}

type systemFS struct {
	getenv func(string) string
}

func (f systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (f systemFS) ReadText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (f systemFS) WriteText(path string, text string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, []byte(text), 0o644)
}

func (f systemFS) Mkdir(path string, parents bool, existOK bool) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	if !parents {
		return os.Mkdir(path, 0o755)
	}
	if existOK {
		return os.MkdirAll(path, 0o755)
	}
	if _, err := os.Stat(path); err == nil {
		return os.ErrExist
	}
	return os.MkdirAll(path, 0o755)
}
