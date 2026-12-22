//go:build windows

package secrets

import (
	"syscall"
	"unsafe"
)

// Windows 上从 exe 的文件资源里取版本（取不到 → `""`）。
//
// 与 Python 侧的对应：那边是 `ctypes.WinDLL("version")` + `VS_FIXEDFILEINFO`；这边用
// `syscall.NewLazyDLL("version.dll")`（**不引新依赖**）。
// 为什么要它（v0.27.0 真机实测）：**Windows OpenSSH 的 `ssh -V` 不往管道写**（重定向到文件后
// 0 字节、退出码 255），所以版本号只能从文件资源里拿。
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
	// VS_FIXEDFILEINFO 里版本在**第 3、4 个** DWORD（前两个是 dwSignature/dwStrucVersion）
	fields := (*[13]uint32)(value)
	return FormatFileVersion(fields[2], fields[3])
}
