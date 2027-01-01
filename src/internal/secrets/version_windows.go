//go:build windows

package secrets

import (
	"syscall"
	"unsafe"
)

func windowsFileVersion(path string) string {
	version := syscall.NewLazyDLL("version.dll")
	getSize := version.NewProc("GetFileVersionInfoSizeW")
	getInfo := version.NewProc("GetFileVersionInfoW")
	query := version.NewProc("VerQueryValueW")
	if err := version.Load(); err != nil {
		return ""
	}
	file, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	size, _, _ := getSize.Call(uintptr(unsafe.Pointer(file)), 0)
	if size == 0 {
		return ""
	}
	buffer := make([]byte, size)
	ok, _, _ := getInfo.Call(uintptr(unsafe.Pointer(file)), 0, size,
		uintptr(unsafe.Pointer(&buffer[0])))
	if ok == 0 {
		return ""
	}
	root, err := syscall.UTF16PtrFromString(`\`)
	if err != nil {
		return ""
	}
	var value unsafe.Pointer
	var length uint32
	ok, _, _ = query.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(root)),
		uintptr(unsafe.Pointer(&value)), uintptr(unsafe.Pointer(&length)))
	if ok == 0 || value == nil {
		return ""
	}
	fields := (*[13]uint32)(value)
	return FormatFileVersion(fields[2], fields[3])
}
