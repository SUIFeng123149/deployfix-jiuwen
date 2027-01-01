package engine

import "syscall"

func errnoAccessDenied(errno syscall.Errno) bool {
	return errno == 10013 || errno == 5
}
