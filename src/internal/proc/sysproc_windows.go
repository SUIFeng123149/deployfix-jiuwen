//go:build windows

package proc

import (
	"os/exec"
	"syscall"
)

const NativeWindows = true

// CreateBreakawayFromJob is Windows CREATE_BREAKAWAY_FROM_JOB. Background
// services must not be killed by a parent MCP runtime Job Object closing.
const CreateBreakawayFromJob = 0x01000000

// CreateNewProcessGroup is Windows CREATE_NEW_PROCESS_GROUP.
const CreateNewProcessGroup = 0x00000200

// applyHiddenWindow 在原生 Windows 上给子进程加 `CREATE_NO_WINDOW`（别弹控制台窗口）。
// `hide=false`（要用户看得见窗口，例如跑他们自己的交互式命令）时什么都不做。
func applyHiddenWindow(cmd *exec.Cmd, hide bool) {
	if !hide {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= CreateNoWindow
}

func applyNewSession(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= CreateNewProcessGroup | CreateBreakawayFromJob
}

// retryStartBreakaway retries a background launch with CREATE_BREAKAWAY_FROM_JOB.
// It is used only after a failed Start and only on native Windows.
func retryStartBreakaway(cmd *exec.Cmd) bool {
	if cmd == nil || cmd.Process != nil || cmd.SysProcAttr == nil {
		return false
	}
	cmd.SysProcAttr.CreationFlags |= CreateBreakawayFromJob
	if err := cmd.Start(); err != nil {
		cmd.SysProcAttr.CreationFlags &^= CreateBreakawayFromJob
		return false
	}
	return true
}
