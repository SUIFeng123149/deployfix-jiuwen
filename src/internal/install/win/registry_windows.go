//go:build windows

package win

import (
	"fmt"
	"syscall"
	"unsafe"
)

// 生产**注册表原语**（只有 Windows 才编进来）。**闸门挂在它身上**
// （`DEPLOYFIX_WININSTALL_ALLOW_REGISTRY`，默认关着）：关着时一个键都不碰。
//
// **为什么走 `NewLazyDLL("advapi32.dll")` 而不是某个现成包**（两条都是实测结论）：
//
//   - 标准库 `syscall` 只导出了 `RegCloseKey` / `RegOpenKeyEx` / `RegQueryValueEx` /
//     `RegQueryInfoKey` / `RegEnumKeyEx` —— **没有** `RegCreateKeyEx` / `RegSetValueEx` /
//     `RegDeleteKeyEx`（本层要写 ARP 条目，三个都少不了）；
//   - `golang.org/x/sys/windows/registry` 在模块缓存里（`x/sys@v0.22.0`），但它在本仓库的
//     `go.mod` 里是 **`// indirect`** —— 直接 import 会把它变成直接依赖（`go.mod` 是**共享资源**，
//     改动属于合并轮，本轮的边界是"只加新包"）。
//
// 所以：**只用标准库**，自己按 Win32 原型调 advapi32（三个 `...W` 宽字符版）。
//
// **只认 HKCU**（D4）：`registryRoot` 对别的根一律回错，注释与错误文案里都写着为什么。

var (
	advapi32            = syscall.NewLazyDLL("advapi32.dll")
	procRegCreateKeyExW = advapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW  = advapi32.NewProc("RegSetValueExW")
	procRegDeleteKeyExW = advapi32.NewProc("RegDeleteKeyExW")
)

// keyWow64_64KEY 复刻 `winreg.DeleteKeyEx` 的默认 `access=KEY_WOW64_64KEY`。
//
// **不写它就是个真 bug**：32 位进程下 `HKCU\Software` 会被重定向到 `Wow6432Node`，
// 于是"装上去了但卸载不掉"。参考实现用的是 `DeleteKeyEx`（显式 64 位视图），
// 这里照抄那个语义。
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
		// 哨兵在**真写注册表之前** +1（关着闸门时到不了这里，恒 0）。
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
			// 参考实现把 `FileNotFoundError` 当成"删不存在的不算失败"。
			return ErrRegistryKeyNotFound
		}
		return errno
	}
}

// systemWinregAvailable 回答"`import winreg` 会不会成功"。
// Windows 上标准库恒在 ⇒ nil；这一条缝存在的意义是让非 Windows 的那一支也可注入。
func systemWinregAvailable() error { return nil }

// registryRoot 把 hive 名折成注册表根句柄。**只认 HKCU**（D4）。
func registryRoot(hive string) (syscall.Handle, error) {
	if hive == RegistryHiveCurrentUser {
		return syscall.HKEY_CURRENT_USER, nil
	}
	return 0, fmt.Errorf("win: 只写 %s（D4：优先免提权路径，系统级注册表要用户自己以管理员身份动手）—— 收到 %q",
		RegistryHiveCurrentUser, hive)
}
