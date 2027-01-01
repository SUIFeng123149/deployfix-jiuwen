package k8senv

import (
	"errors"
	"os"
	"sync/atomic"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
)

// externalCalls 是落痕哨兵：生产子进程原语真的起了几次进程。
var externalCalls atomic.Int64

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

func ResetSentinels() { externalCalls.Store(0) }

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
}

func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	deps := Deps{
		Which:   Which,
		Run:     gatedRun(getenv),
		GateEnv: getenv,
	}
	return deps.Require()
}

func Which(name string) string { return shellenv.LookPath(name) }

func gatedRun(getenv func(string) string) RunFunc {
	return func(argv []string, timeoutSeconds int) (*RunResult, error) {
		if GateClosed(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("k8senv: 空 argv")
		}
		externalCalls.Add(1)
		options := proc.Options{}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		result, err := proc.RunText(argv, options)
		if err != nil {
			if errors.Is(err, proc.ErrTimeout) {
				return nil, ErrRunTimeout
			}
			return nil, err
		}
		// `_capture` 拿的是 `(stdout or "") + (stderr or "")`。
		return &RunResult{Code: result.ReturnCode,
			Output: result.Stdout + result.Stderr}, nil
	}
}

// ErrRunTimeout 是"子进程超时"的哨兵（对应 `subprocess.TimeoutExpired`；`_capture` 折成 -1）。
var ErrRunTimeout = errors.New("命令超时")
