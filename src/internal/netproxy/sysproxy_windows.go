//go:build windows

package netproxy

import (
	"syscall"
	"unsafe"
)

const (
	hkeyCurrentUser     = 0x80000001
	keyRead             = 0x20019
	regSZ               = 1
	regDWORD            = 4
	internetSettingsKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	// maxProxyValueBytes 单个注册表值读取缓冲（ProxyServer 是短字符串，4KB 足够）。
	maxProxyValueBytes = 4096
)

var (
	advapi32             = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
)

func systemProxyValues() (bool, string, bool) {
	subkey, err := syscall.UTF16PtrFromString(internetSettingsKey)
	if err != nil {
		return false, "", false
	}
	var handle syscall.Handle
	subkeyPtr := unsafe.Pointer(subkey)
	handlePtr := unsafe.Pointer(&handle)
	code, _, _ := procRegOpenKeyExW.Call(uintptr(hkeyCurrentUser), uintptr(subkeyPtr), 0,
		uintptr(keyRead), uintptr(handlePtr))
	if code != 0 {
		return false, "", false
	}
	defer func() { _, _, _ = procRegCloseKey.Call(uintptr(handle)) }()

	enabled, ok := regDWORDValue(handle, "ProxyEnable")
	if !ok {
		return false, "", false
	}
	server, ok := regStringValue(handle, "ProxyServer")
	if !ok {
		return false, "", false
	}
	return enabled != 0, server, true
}

func regDWORDValue(handle syscall.Handle, name string) (uint32, bool) {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, false
	}
	var valueType uint32
	var data uint32
	size := uint32(unsafe.Sizeof(data))
	ptr := unsafe.Pointer(namePtr)
	typePtr := unsafe.Pointer(&valueType)
	dataPtr := unsafe.Pointer(&data)
	sizePtr := unsafe.Pointer(&size)
	code, _, _ := procRegQueryValueExW.Call(uintptr(handle), uintptr(ptr), 0,
		uintptr(typePtr), uintptr(dataPtr), uintptr(sizePtr))
	if code != 0 || valueType != regDWORD {
		return 0, false
	}
	return data, true
}

func regStringValue(handle syscall.Handle, name string) (string, bool) {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false
	}
	var valueType uint32
	buffer := make([]uint16, maxProxyValueBytes/2)
	size := uint32(len(buffer) * 2)
	ptr := unsafe.Pointer(namePtr)
	typePtr := unsafe.Pointer(&valueType)
	bufferPtr := unsafe.Pointer(&buffer[0])
	sizePtr := unsafe.Pointer(&size)
	code, _, _ := procRegQueryValueExW.Call(uintptr(handle), uintptr(ptr), 0,
		uintptr(typePtr), uintptr(bufferPtr), uintptr(sizePtr))
	if code != 0 || valueType != regSZ {
		return "", false
	}
	return syscall.UTF16ToString(buffer), true
}
