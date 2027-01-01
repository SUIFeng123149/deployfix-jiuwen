//go:build windows

package win

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	advapi32            = syscall.NewLazyDLL("advapi32.dll")
	procRegCreateKeyExW = advapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW  = advapi32.NewProc("RegSetValueExW")
	procRegDeleteKeyExW = advapi32.NewProc("RegDeleteKeyExW")
)

const keyWow64_64KEY = 0x0100

func systemSetRegistryValues(getenv func(string) string) RegistrySink {
	return func(hive string, key string, values []RegistryValue) error {
		if GateClosedRegistry(getenv) {
			return ErrRegistryGateClosed
		}
		root, err := registryRoot(hive)
		if err != nil {
			return err
		}
		subkey, err := syscall.UTF16FromString(key)
		if err != nil {
			return err
		}
		var handle syscall.Handle
		var disposition uint32
		registryCalls.Add(1)
		code, _, _ := procRegCreateKeyExW.Call(
			uintptr(root),
			uintptr(unsafe.Pointer(&subkey[0])),
			0, // lpReserved
			0, // lpClass
			0, // dwOptions
			uintptr(syscall.KEY_WRITE),
			0, // lpSecurityAttributes
			uintptr(unsafe.Pointer(&handle)),
			uintptr(unsafe.Pointer(&disposition)))
		if code != 0 {
			return syscall.Errno(code)
		}
		defer func() { _, _, _ = advapi32.NewProc("RegCloseKey").Call(uintptr(handle)) }()
		for _, value := range values {
			name, nameErr := syscall.UTF16FromString(value.Name)
			if nameErr != nil {
				return nameErr
			}
			if value.Kind == RegistryKindDWORD {
				number := uint32(value.Number)
				code, _, _ := procRegSetValueExW.Call(
					uintptr(handle),
					uintptr(unsafe.Pointer(&name[0])),
					0,
					uintptr(syscall.REG_DWORD),
					uintptr(unsafe.Pointer(&number)),
					4)
				if code != 0 {
					return syscall.Errno(code)
				}
				continue
			}
			text, textErr := syscall.UTF16FromString(value.Text)
			if textErr != nil {
				return textErr
			}
			code, _, _ := procRegSetValueExW.Call(
				uintptr(handle),
				uintptr(unsafe.Pointer(&name[0])),
				0,
				uintptr(syscall.REG_SZ),
				uintptr(unsafe.Pointer(&text[0])),
				uintptr(len(text)*2))
			if code != 0 {
				return syscall.Errno(code)
			}
		}
		return nil
	}
}

func systemDeleteRegistryKey(getenv func(string) string) RegistryDelete {
	return func(hive string, key string) error {
		if GateClosedRegistry(getenv) {
			return ErrRegistryGateClosed
		}
		root, err := registryRoot(hive)
		if err != nil {
			return err
		}
		subkey, err := syscall.UTF16FromString(key)
		if err != nil {
			return err
		}
		registryCalls.Add(1)
		code, _, _ := procRegDeleteKeyExW.Call(
			uintptr(root),
			uintptr(unsafe.Pointer(&subkey[0])),
			uintptr(keyWow64_64KEY),
			0)
		if code == 0 {
			return nil
		}
		errno := syscall.Errno(code)
		if errno == syscall.ERROR_FILE_NOT_FOUND || errno == syscall.ERROR_PATH_NOT_FOUND {
			return ErrRegistryKeyNotFound
		}
		return errno
	}
}

func systemWinregAvailable() error { return nil }

func registryRoot(hive string) (syscall.Handle, error) {
	if hive == RegistryHiveCurrentUser {
		return syscall.HKEY_CURRENT_USER, nil
	}
	return 0, fmt.Errorf("win: 只写 %s（D4：优先免提权路径，系统级注册表要用户自己以管理员身份动手）—— 收到 %q",
		RegistryHiveCurrentUser, hive)
}
