package k8senv

import (
	"errors"
	"os"
	"sync/atomic"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
)

// 生产装配 —— 把 `Deps` 的注入点接上**真实现**（照 `internal/intake` / `internal/compose` /
// `internal/tools` 的模式：装配集中在一处 + `Require()` 逐项点名 + 两个守卫单测）。
//
// **闸门挂在生产原语上**（§10.4 第 108 条）：`Run` 关着时**一个进程都不起**，
// 并把 `ErrSubprocessGateClosed` **上抛**（不是折成"命令失败了"）。

// externalCalls 是落痕哨兵：生产子进程原语真的起了几次进程。
var externalCalls atomic.Int64

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// ResetSentinels 把落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() { externalCalls.Store(0) }

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以只跑闸门关着的那条路。
	GateEnv func(string) string
}

// System 是**生产用**的 `Deps`（3 个注入点全部接上真实现）。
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

// Which 是 `shutil.which` 的真实现（只读 PATH，不是危险原语 —— 不挂闸门）。
func Which(name string) string { return shellenv.LookPath(name) }

// gatedRun 生产子进程原语：**闸门挂在它身上**（关着时一个进程都不起）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`）。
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
