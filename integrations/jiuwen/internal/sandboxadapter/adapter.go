package sandboxadapter

import (
	"context"
	"errors"
)

var ErrTier3NeverAuto = errors.New("T3 危险命令永不自动执行（本层不代审批）")

var ErrSandboxUnavailable = errors.New("沙箱不可用：拒绝执行（不退回进程内）")

// Command 是一次待执行命令（本层只关心 argv、T 级与工作目录）。
type Command struct {
	Argv []string
	Tier int
	Dir  string
}

type Result struct {
	ExitCode  int
	Stdout    string
	Stderr    string
	Sandboxed bool
}

// Runner 是执行器接口。两个实现：Noop（现状）与 Jiuwen（下沉）。
type Runner interface {
	Run(ctx context.Context, cmd Command) (Result, error)
}

type Noop struct {
	RunInProcess func(context.Context, Command) (Result, error)
}

// Run 执行一次命令。没有进程内执行器时如实报错（不假装成功）。
func (n Noop) Run(ctx context.Context, cmd Command) (Result, error) {
	if cmd.Tier >= 3 {
		return Result{}, ErrTier3NeverAuto
	}
	if n.RunInProcess == nil {
		return Result{}, errors.New("未接线：Noop 执行器没有 RunInProcess")
	}
	result, err := n.RunInProcess(ctx, cmd)
	result.Sandboxed = false
	return result, err
}

// Jiuwen 是开关打开时的实现：T2+ 交给沙箱，T0/T1 仍在进程内。
type Jiuwen struct {
	RunInSandbox func(context.Context, Command) (Result, error)
	RunInProcess func(context.Context, Command) (Result, error)
}

// Run 执行一次命令，按 T 级分流。
func (j Jiuwen) Run(ctx context.Context, cmd Command) (Result, error) {
	if cmd.Tier >= 3 {
		return Result{}, ErrTier3NeverAuto
	}
	if cmd.Tier < 2 {
		if j.RunInProcess == nil {
			return Result{}, errors.New("未接线：T0/T1 需要 RunInProcess")
		}
		result, err := j.RunInProcess(ctx, cmd)
		result.Sandboxed = false
		return result, err
	}
	if j.RunInSandbox == nil {
		return Result{}, ErrSandboxUnavailable
	}
	return j.RunInSandbox(ctx, cmd)
}

// Select 按开关挑执行器（生产入口用它；单测直接构两个实现）。
func Select(enabled bool, inProcess, inSandbox func(context.Context, Command) (Result, error)) Runner {
	if enabled {
		return Jiuwen{RunInSandbox: inSandbox, RunInProcess: inProcess}
	}
	return Noop{RunInProcess: inProcess}
}
