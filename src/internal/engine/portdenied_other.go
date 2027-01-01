//go:build !windows

package engine

import "syscall"

func errnoAccessDenied(errno syscall.Errno) bool {
	return errno == syscall.EACCES || errno == syscall.EPERM
}
