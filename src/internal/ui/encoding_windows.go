//go:build windows

package ui

import (
	"strconv"
	"syscall"
	"unsafe"
)

var (
	kernel32ui              = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleOutputCP  = kernel32ui.NewProc("GetConsoleOutputCP")
	procGetACP              = kernel32ui.NewProc("GetACP")
	procGetConsoleMode      = kernel32ui.NewProc("GetConsoleMode")
	procWideCharToMultiByte = kernel32ui.NewProc("WideCharToMultiByte")
)

func systemTargetEncoding(stream string) string {
	if streamIsConsole(stream) {
		return "cp" + strconv.FormatUint(uint64(getConsoleOutputCP()), 10)
	}
	return "cp" + strconv.FormatUint(uint64(getAnsiCodePage()), 10)
}

func streamIsConsole(stream string) bool {
	handle := syscall.Stdout
	if stream == "stderr" {
		handle = syscall.Stderr
	}
	var mode uint32
	ok, _, _ := procGetConsoleMode.Call(uintptr(handle), uintptr(unsafe.Pointer(&mode)))
	return ok != 0
}

func getConsoleOutputCP() uint32 {
	code, _, _ := procGetConsoleOutputCP.Call()
	return uint32(code)
}

func getAnsiCodePage() uint32 {
	code, _, _ := procGetACP.Call()
	return uint32(code)
}

func systemCodePageCanEncode(code uint32, text string) bool {
	if text == "" {
		return true
	}
	wide, err := syscall.UTF16FromString(text)
	if err != nil { // 内嵌 NUL 之类：Python 侧也是不可编码
		return false
	}
	length := uintptr(len(wide) - 1) // 去掉尾部 NUL
	need, _, _ := procWideCharToMultiByte.Call(uintptr(code), 0,
		uintptr(unsafe.Pointer(&wide[0])), length, 0, 0, 0, 0)
	if need == 0 {
		return false
	}
	buffer := make([]byte, need)
	usedDefault := int32(0)
	written, _, _ := procWideCharToMultiByte.Call(uintptr(code), 0,
		uintptr(unsafe.Pointer(&wide[0])), length,
		uintptr(unsafe.Pointer(&buffer[0])), need, 0,
		uintptr(unsafe.Pointer(&usedDefault)))
	return written != 0 && usedDefault == 0
}
