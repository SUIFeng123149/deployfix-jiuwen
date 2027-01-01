//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

// NativeWindows 在非 Windows 上恒为 false（WSL 里的 Linux 进程走这条）。
const NativeWindows = false

func applyHiddenWindow(cmd *exec.Cmd, hide bool) {}

func applyNewSession(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}

// retryStartBreakaway is a no-op on POSIX; Setsid already detaches the child.
func retryStartBreakaway(cmd *exec.Cmd) bool { return false }
