//go:build windows

package deployed

import "deployfix/src/internal/winhost"

// platformPIDAlive 在原生 Windows 上走 `winhost`（tasklist/CIM 那套），与 Python 的
// `os.name == "nt"` 分支一致。
func platformPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return winhost.PidAlive(winhost.System(), pid)
}
