//go:build clientgui && windows

package main

import "syscall"

func consoleAttached() bool {
	stdout, err := syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE)
	return err == nil && stdout != 0 && stdout != syscall.InvalidHandle
}
