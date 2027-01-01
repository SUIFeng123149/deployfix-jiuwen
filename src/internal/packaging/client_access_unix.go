//go:build !windows

package packaging

import "syscall"

func unixAccessExecutable(path string) bool {
	return syscall.Access(path, 1) == nil // 1 == X_OK
}
