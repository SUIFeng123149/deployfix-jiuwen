//go:build !windows

package deployed

import (
	"errors"
	"syscall"
)

// platformPIDAlive 这个 pid 还活着吗？POSIX 走 `kill(pid, 0)`（与 Python `_pid_alive` 的分支一致）。
//
// 权限等其它情况**当作活着**（不误报）；只有 `ESRCH`（进程不存在）才算死了。
// 为什么必须分平台：`winhost.PidAlive` 在 Linux（WSL 里的测试/部署）看不到 POSIX 子进程 →
// 一律返回 false，会让"存活探测"把正常的服务判成秒死。
func platformPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	if errors.Is(err, syscall.ESRCH) {
		return false
	}
	return true
}
