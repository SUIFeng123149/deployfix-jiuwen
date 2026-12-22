//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

// NativeWindows 在非 Windows 上恒为 false（WSL 里的 Linux 进程走这条）。
const NativeWindows = false

// applyHiddenWindow 在非 Windows 上是**空操作**：`SysProcAttr.CreationFlags` 是平台专属字段，
// 给 Linux 传会直接报错（Python 侧同理：只有 `os.name == "nt"` 才给 creationflags）。
func applyHiddenWindow(cmd *exec.Cmd, hide bool) {}

// applyNewSession 对应 Python `Popen(start_new_session=True)`：POSIX 上开新会话
// （妙手退出后服务继续跑 —— 这就是「部署出来的目录删不掉」的由来，v0.56.42）。
func applyNewSession(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}
