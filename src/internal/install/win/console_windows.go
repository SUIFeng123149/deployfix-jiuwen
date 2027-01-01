//go:build windows

package win

import (
	"os"
	"syscall"
)

var (
	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	procAttachConsole = kernel32.NewProc("AttachConsole")
)

const attachParentProcess = ^uintptr(0)

func systemStdoutPresent() bool {
	handle, err := syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE)
	if err != nil {
		return false
	}
	return handle != 0 && handle != syscall.InvalidHandle
}

func systemAttachConsole() bool {
	code, _, _ := procAttachConsole.Call(attachParentProcess)
	if code == 0 {
		return false
	}
	out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	errOut, errErr := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if errErr != nil {
		return false
	}
	os.Stdout = out
	os.Stderr = errOut
	return true
}
