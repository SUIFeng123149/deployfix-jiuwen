package deps

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/verify"
)

var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程（`docker compose up -d` / `down`）。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产端口探测原语真的探了几次（`_wait_port` 的每一轮）。
func NetworkCalls() int64 { return networkCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（`deployfix-deps.yml` + 一次 `mkdir -p`）。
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
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
	verifyDeps := verify.System(verify.SystemOptions{GateEnv: getenv})
	return Deps{
		FS:  systemFS{getenv: getenv},
		Run: gatedRun(getenv),
		ResolveCompose: func() []string {
			return composeDeps.ResolveCompose(nil)
		},
		PortReachable: gatedPortReachable(getenv, verifyDeps),
		Sleep:         func(seconds float64) { time.Sleep(time.Duration(seconds * float64(time.Second))) },
		Monotonic:     func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
		GateEnv:       getenv,
	}.Require()
}

// ── 生产原语 ────────────────────────────────────────────────────────────────

func gatedRun(getenv func(string) string) RunFunc {
	return func(argv []string, timeoutSeconds int) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("deps: 空 argv")
		}
		externalCalls.Add(1)
		options := proc.Options{}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		result, err := proc.RunText(argv, options)
		if err != nil {
			return nil, err
		}
		return &RunResult{Code: result.ReturnCode, Stdout: result.Stdout, Stderr: result.Stderr}, nil
	}
}

func gatedPortReachable(getenv func(string) string, verifyDeps verify.Deps) func(int, float64) bool {
	return func(port int, timeoutSeconds float64) bool {
		if GateClosedNetwork(getenv) {
			return false
		}
		networkCalls.Add(1)
		reachable, err := verify.PortReachable(verifyDeps, port, "127.0.0.1", timeoutSeconds)
		if err != nil {
			return false // 闸门/异常一律折成"没探到"（与 `_port_reachable` 返回 bool 同形）
		}
		return reachable
	}
}

type systemFS struct {
	getenv func(string) string
}

func (f systemFS) Rglob(root string, pattern string) []string {
	out := []string{}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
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

func (f systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (f systemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (f systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ReadText 对应 `read_text(encoding="utf-8", errors="ignore")`（`ToValidUTF8(s, "")` = 整段丢）。
func (f systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), ""), nil
}

func (f systemFS) WriteText(path string, text string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(path, []byte(text), 0o644)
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
