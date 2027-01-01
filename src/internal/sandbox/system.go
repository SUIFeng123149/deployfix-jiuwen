package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
)

// EnvAllowSubprocess 闸门：真起 `git` 子进程。
const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

// systemRunner 真 runner（只能从 `internal/proc` 起子进程：`exec_guard` 扫全树）。
var systemRunner = defaultSystemRunner

// externalCalls 落痕哨兵：生产原语真的起了子进程才 +1（闸门关着时恒 0）。
var externalCalls atomic.Int64

func ExternalCalls() int64 { return externalCalls.Load() }

func ResetExternalCalls() { externalCalls.Store(0) }

// GateClosed 如实回答"子进程闸门是不是关着"。
func GateClosed(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	switch strings.ToLower(strings.TrimSpace(getenv(EnvAllowSubprocess))) {
	case "1", "true", "yes", "on":
		return false
	}
	return true
}

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
	Now     func() string
}

func AnalyzerSystem() AnalyzerDeps {
	deps := AnalyzerDeps{Platform: pythonPlatform}
	deps.Require()
	return deps
}

// SnapshotSystem 装配快照面的生产注入点。
func SnapshotSystem(opts SystemOptions) SnapshotDeps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	now := opts.Now
	if now == nil {
		now = func() string { return FormatISOUTC(time.Now()) }
	}
	deps := SnapshotDeps{FS: systemFS{}, Run: gatedRunner(getenv), Now: now}
	deps.Require()
	return deps
}

func gatedRunner(getenv func(string) string) RunFunc {
	return func(argv []string, timeoutSeconds int) (*RunResult, error) {
		if GateClosed(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		return systemRunner(argv, timeoutSeconds)
	}
}

// ErrSubprocessGateClosed 生产 runner 在闸门关着时交回的 error
// （`RecordExecPre` 把它折成"两条 git 事实都空"，见文件头）。
var ErrSubprocessGateClosed = gateClosedError{}

type gateClosedError struct{}

func (gateClosedError) Error() string {
	return "子进程未启动（闸门未开：" + EnvAllowSubprocess + "=1 —— `git rev-parse`/`git status` " +
		"要起子进程，见 docs/go-architecture.md §10.4 第 55 条）"
}

func defaultSystemRunner(argv []string, timeoutSeconds int) (*RunResult, error) {
	externalCalls.Add(1)
	options := proc.Options{}
	if timeoutSeconds > 0 {
		options.Timeout = time.Duration(timeoutSeconds) * time.Second
	}
	result, err := proc.RunText(argv, options)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, nil
	}
	return &RunResult{Code: result.ReturnCode, Stdout: result.Stdout, Stderr: result.Stderr}, nil
}

// pythonPlatform 对应 `sys.platform`（`"win32"` / `"linux"` / `"darwin"`）。
func pythonPlatform() string {
	if isWindowsHost() {
		return "win32"
	}
	return hostGOOS()
}

// systemFS 是"读写这台机器"的真实现（快照层的全部文件原语）。
type systemFS struct{}

// Mkdir 对应 `Path(p).mkdir(mode=0o777, parents=..., exist_ok=...)`。
func (systemFS) Mkdir(path string, parents bool, existOK bool) error {
	if parents {
		if existOK {
			return os.MkdirAll(path, 0o777)
		}
		return os.MkdirAll(path, 0o777)
	}
	if existOK {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
	}
	return os.Mkdir(path, 0o777)
}

// Exists 对应 `Path(p).exists()`。
func (systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// IsFile 对应 `Path(p).is_file()`。
func (systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ReadText 对应 `Path(p).read_text(encoding="utf-8")`（读不到就是 error）。
func (systemFS) ReadText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(raw), ""), nil
}

// AppendText 对应 `path.open("a", encoding="utf-8")` + `write(text)`。
func (systemFS) AppendText(path string, text string) error {
	handle, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	_, err = handle.WriteString(text)
	return err
}

func (systemFS) Copy2(src string, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

// Unlink 对应 `Path(p).unlink()`。
func (systemFS) Unlink(path string) error { return os.Remove(path) }

func ShellenvSplit(platform string) func(string) ([]string, error) {
	return func(text string) ([]string, error) { return shellenv.SplitCommandLine(text, platform) }
}
