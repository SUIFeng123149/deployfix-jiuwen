//go:build windows

package proc

import (
	"os/exec"
	"syscall"
)

// NativeWindows 表示"真的在 Windows 上跑"（不是 WSL 里的 Linux 进程）。
// `creationflags` 是 Windows 专属参数 —— 在 WSL 里给 Linux Python/Go 传会直接报错，
// 所以只有本文件（windows 构建）才会设置它。
const NativeWindows = true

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

// applyNewSession 在原生 Windows 上是**空操作**：Python 的 `start_new_session=True`
// 只在 POSIX 有意义（Windows 没有会话组，传了也被忽略）—— 保持同一语义，别自作主张加 Job Object。
func applyNewSession(cmd *exec.Cmd) {}
