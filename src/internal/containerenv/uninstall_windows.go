//go:build windows

package containerenv

import (
	"syscall"
	"unsafe"
)

// 卸载注册表项（`HKLM\…\Uninstall` 与 `HKCU\…\Uninstall`）。
const (
	hkeyLocalMachine = 0x80000002
	hkeyCurrentUser  = 0x80000001
	keyRead          = 0x20019
	regSZ            = 1
)

var (
	advapi32             = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
	procRegQueryInfoKeyW = advapi32.NewProc("RegQueryInfoKeyW")
	procRegEnumKeyExW    = advapi32.NewProc("RegEnumKeyExW")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
)

// systemUninstallNames 读两个根的卸载注册表项，收集 `DisplayName`
// （对应 Python 的 `_registry_uninstall_names`：**只读**，任何一步失败就跳过）。
func systemUninstallNames() []string {
	return UninstallNames(readUninstallRoot)
}

// readUninstallRoot 列出一个根下的全部 DisplayName。
func readUninstallRoot(root string) ([]string, error) {
	var hive uintptr
	switch root {
	case "HKLM":
		hive = hkeyLocalMachine
	case "HKCU":
		hive = hkeyCurrentUser
	default:
		return nil, syscall.ERROR_FILE_NOT_FOUND
	}
	subkey, err := syscall.UTF16PtrFromString(registrySubkey)
	if err != nil {
		return nil, err
	}
	var handle syscall.Handle
	subkeyPtr := unsafe.Pointer(subkey)
	handlePtr := unsafe.Pointer(&handle)
	code, _, _ := procRegOpenKeyExW.Call(hive, uintptr(subkeyPtr), 0, uintptr(keyRead),
		uintptr(handlePtr))
	if code != 0 {
		return nil, syscall.Errno(code)
	}
	defer func() { _, _, _ = procRegCloseKey.Call(uintptr(handle)) }()

	subkeys, code := subkeyCount(handle)
	if code != 0 {
		return nil, syscall.Errno(code)
	}
	names := []string{}
	for index := uint32(0); index < subkeys; index++ {
		name, code := enumSubkey(handle, index)
		if code != 0 {
			continue // 某一项读不到就跳过（与参考实现一致）
		}
		display, ok := displayName(handle, name)
		if !ok {
			continue
		}
		names = append(names, display)
	}
	return names, nil
}

// subkeyCount `RegQueryInfoKeyW` 的第一个输出参数（子键个数）。
func subkeyCount(handle syscall.Handle) (uint32, uintptr) {
	var count uint32
	countPtr := unsafe.Pointer(&count)
	code, _, _ := procRegQueryInfoKeyW.Call(uintptr(handle), 0, 0, 0, uintptr(countPtr),
		0, 0, 0, 0, 0, 0, 0)
	return count, code
}

// enumSubkey 枚举第 index 个子键的名字。
func enumSubkey(handle syscall.Handle, index uint32) (string, uintptr) {
	buffer := make([]uint16, 512)
	size := uint32(len(buffer))
	bufferPtr := unsafe.Pointer(&buffer[0])
	sizePtr := unsafe.Pointer(&size)
	code, _, _ := procRegEnumKeyExW.Call(uintptr(handle), uintptr(index), uintptr(bufferPtr),
		uintptr(sizePtr), 0, 0, 0, 0)
	if code != 0 {
		return "", code
	}
	return syscall.UTF16ToString(buffer), 0
}

// displayName 打开某个子键读 `DisplayName`。
func displayName(handle syscall.Handle, subkey string) (string, bool) {
	name, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return "", false
	}
	// 打开子键：注意这里用 `handle` 当父键，`hive` 参数为 0。
	keyNamePtr := unsafe.Pointer(name)
	var opened syscall.Handle
	openedPtr := unsafe.Pointer(&opened)
	code, _, _ := procRegOpenKeyExW.Call(uintptr(handle), uintptr(keyNamePtr), 0,
		uintptr(keyRead), uintptr(openedPtr))
	if code != 0 {
		return "", false
	}
	defer func() { _, _, _ = procRegCloseKey.Call(uintptr(opened)) }()

	valueName, err := syscall.UTF16PtrFromString("DisplayName")
	if err != nil {
		return "", false
	}
	var valueType uint32
	buffer := make([]uint16, 512)
	size := uint32(len(buffer) * 2)
	valueNamePtr := unsafe.Pointer(valueName)
	typePtr := unsafe.Pointer(&valueType)
	bufferPtr := unsafe.Pointer(&buffer[0])
	sizePtr := unsafe.Pointer(&size)
	code, _, _ = procRegQueryValueExW.Call(uintptr(opened), uintptr(valueNamePtr), 0,
		uintptr(typePtr), uintptr(bufferPtr), uintptr(sizePtr))
	if code != 0 || valueType != regSZ {
		return "", false
	}
	return syscall.UTF16ToString(buffer), true
}
