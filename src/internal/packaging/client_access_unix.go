//go:build !windows

package packaging

import "syscall"

// unixAccessExecutable 对应 `os.access(path, os.X_OK)` 的 POSIX 那一半（**真的问内核**，
// 不是拿 `Perm()&0o111` 猜 —— 目录/挂载参数会影响结论）。
func unixAccessExecutable(path string) bool {
	return syscall.Access(path, 1) == nil // 1 == X_OK
}
