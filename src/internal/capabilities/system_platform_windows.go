//go:build windows

package capabilities

import (
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	hkeyLocalMachine = 0x80000002
	keyRead          = 0x20019
	regTypeSZ        = 1
	regTypeDWORD     = 4

	winCurrentVersionKey = `SOFTWARE\Microsoft\Windows NT\CurrentVersion`
)

var (
	advapi32             = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
)

// platformRelease `str(sys.getwindowsversion().major)`。
func platformRelease() string {
	major, _, _ := windowsVersionParts()
	return major
}

func platformWin32Ver() []string {
	major, minor, build := windowsVersionParts()
	if major == "" {
		return []string{}
	}
	version := major
	if minor != "" || build != "" {
		version = major + "." + orZero(minor) + "." + orZero(build)
	}
	return []string{major, version}
}

// orZero 缺段补 "0"（保持 "10.0.22631" 这种形状，别产出 "10..22631"）。
func orZero(text string) string {
	if text == "" {
		return "0"
	}
	return text
}

// windowsVersionParts 读注册表拿 `(major, minor, build)`；读不到一律空串。
func windowsVersionParts() (string, string, string) {
	subkey, err := syscall.UTF16PtrFromString(winCurrentVersionKey)
	if err != nil {
		return "", "", ""
	}
	subkeyPtr := unsafe.Pointer(subkey)
	var handle syscall.Handle
	handlePtr := unsafe.Pointer(&handle)
	code, _, _ := procRegOpenKeyExW.Call(uintptr(hkeyLocalMachine), uintptr(subkeyPtr), 0,
		uintptr(keyRead), uintptr(handlePtr))
	if code != 0 {
		return "", "", ""
	}
	defer func() { _, _, _ = procRegCloseKey.Call(uintptr(handle)) }()

	build, _ := regString(handle, "CurrentBuildNumber")
	if major, ok := regDWORD(handle, "CurrentMajorVersionNumber"); ok {
		minor, _ := regDWORD(handle, "CurrentMinorVersionNumber")
		return strconv.FormatUint(uint64(major), 10), strconv.FormatUint(uint64(minor), 10), build
	}
	// 旧系统（Win7/8）没有上面两个 DWORD，只有 `CurrentVersion`（"6.3"）。
	legacy, ok := regString(handle, "CurrentVersion")
	if !ok {
		return "", "", build
	}
	parts := strings.SplitN(legacy, ".", 3)
	if len(parts) < 2 {
		return "", "", build
	}
	return parts[0], parts[1], build
}

// regDWORD 读一个 DWORD 值。
func regDWORD(handle syscall.Handle, name string) (uint32, bool) {
	valueName, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, false
	}
	var valueType uint32
	var buffer uint32
	size := uint32(4)
	valueNamePtr := unsafe.Pointer(valueName)
	typePtr := unsafe.Pointer(&valueType)
	bufferPtr := unsafe.Pointer(&buffer)
	sizePtr := unsafe.Pointer(&size)
	code, _, _ := procRegQueryValueExW.Call(uintptr(handle), uintptr(valueNamePtr), 0,
		uintptr(typePtr), uintptr(bufferPtr), uintptr(sizePtr))
	if code != 0 || valueType != regTypeDWORD {
		return 0, false
	}
	return buffer, true
}

// regString 读一个 SZ 值。
func regString(handle syscall.Handle, name string) (string, bool) {
	valueName, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false
	}
	var valueType uint32
	buffer := make([]uint16, 256)
	size := uint32(len(buffer) * 2)
	valueNamePtr := unsafe.Pointer(valueName)
	typePtr := unsafe.Pointer(&valueType)
	bufferPtr := unsafe.Pointer(&buffer[0])
	sizePtr := unsafe.Pointer(&size)
	code, _, _ := procRegQueryValueExW.Call(uintptr(handle), uintptr(valueNamePtr), 0,
		uintptr(typePtr), uintptr(bufferPtr), uintptr(sizePtr))
	if code != 0 || valueType != regTypeSZ {
		return "", false
	}
	return syscall.UTF16ToString(buffer), true
}
