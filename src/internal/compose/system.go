package compose

import (
	"os"
	"sync/atomic"
	"time"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
)

var probeCalls atomic.Int64

// ProbeCalls 返回生产原语起进程的累计次数（落痕哨兵）。
func ProbeCalls() int64 { return probeCalls.Load() }

func ResetProbeCalls() { probeCalls.Store(0) }

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	Which   func(name string) string
	Run     RunFunc
	Now     func() float64
	GateEnv func(string) string
}

func System(opts SystemOptions) Deps {
	which := opts.Which
	if which == nil {
		which = shellenv.LookPath
	}
	now := opts.Now
	if now == nil {
		now = monotonicSeconds()
	}
	runner := opts.Run
	if runner == nil {
		runner = systemRun(envOrOS(opts.GateEnv))
	}
	gateEnv := opts.GateEnv
	if gateEnv == nil {
		gateEnv = os.Getenv
	}
	return Deps{Which: which, Run: runner, Now: now, GateEnv: gateEnv}.Require()
}

func envOrOS(getenv func(string) string) func(string) string {
	if getenv == nil {
		return os.Getenv
	}
	return getenv
}

// monotonicSeconds 给一个"进程启动起算的单调秒"（对应 Python 的 `time.monotonic()`：
// 只用于比较差值，绝对值无意义）。
func monotonicSeconds() func() float64 {
	start := time.Now()
	return func() float64 { return time.Since(start).Seconds() }
}

func systemRun(getenv func(string) string) RunFunc {
	return func(argv []string, timeout time.Duration) (int, string, error) {
		if !gateenv.On(getenv, EnvAllowSubprocess) {
			return -1, "", ErrSubprocessGateClosed
		}
		probeCalls.Add(1)
		result, err := proc.RunText(argv, proc.Options{Timeout: timeout})
		if err != nil {
			return -1, "", err
		}
		return result.ReturnCode, result.Stdout + result.Stderr, nil
	}
}
