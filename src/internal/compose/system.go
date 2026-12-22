package compose

import (
	"os"
	"sync/atomic"
	"time"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
)

// 生产装配 —— 把 `Deps` 的四个注入点接上**真实现**（照 `internal/intake` / `internal/capabilities`
// 的模式：装配集中在一处 + `Require()` 逐项点名 + 守卫单测）。
//
// # 落痕哨兵
//
// `probeCalls` 记"生产原语真的起了一次子进程"的次数。闸门关着时它必须恒为 0 ——
// 这是"闸门被绕开"在单测里的唯一观测点（§10.4 第 55/105 条）。
// 它与 `internal/intake.ExternalCalls()` 是**两个**计数器：那一层管 gateway / git 子进程 / clone，
// 这一层管 compose 探测（各层自证，互不掩盖）。
var probeCalls atomic.Int64

// ProbeCalls 返回生产原语起进程的累计次数（落痕哨兵）。
func ProbeCalls() int64 { return probeCalls.Load() }

// ResetProbeCalls 把落痕哨兵清零（单测/验收用；生产代码不调它）。
func ResetProbeCalls() { probeCalls.Store(0) }

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// Which `shutil.which`（nil → `shellenv.LookPath`）。
	Which func(name string) string
	// Run 真起子进程的探测原语（nil → 走 `internal/proc`，**挂闸门**）。
	Run RunFunc
	// Now 单调时钟（nil → `time.Since` 起点算起的秒数）。
	Now func() float64
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
}

// System 是**生产用**的 `Deps`。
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

// envOrOS 生产用的 GateEnv（`nil` → `os.Getenv`）。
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

// systemRun 是 `Run` 的生产实现（真起 `docker compose version` 之类的探测子进程）。
//
// **闸门在**这个原语**上**（docs §10.4 第 108 条）：关着时回 `ErrSubprocessGateClosed`、
// **一个字节都不起进程**；过了闸门才 +1 落痕。返回的文本拼法与参考实现一致
// （`(proc.stdout or "") + (proc.stderr or "")`）。
func systemRun(getenv func(string) string) RunFunc {
	return func(argv []string, timeout time.Duration) (int, string, error) {
		if !gateenv.On(getenv, EnvAllowSubprocess) {
			return -1, "", ErrSubprocessGateClosed
		}
		probeCalls.Add(1) // 落痕哨兵：**真起子进程**才算一次外部原语
		result, err := proc.RunText(argv, proc.Options{Timeout: timeout})
		if err != nil {
			return -1, "", err
		}
		return result.ReturnCode, result.Stdout + result.Stderr, nil
	}
}
