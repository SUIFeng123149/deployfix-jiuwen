//go:build !windows

package win

import "errors"

// 非 Windows 上的**注册表原语**：一律如实回错，**绝不静默返回成功**。
//
// 生产路径上它们其实到不了（`RegisterARP` / `UnregisterARP` 的**第一步**就是
// `os.name != "nt"` ⇒ 回 `False` + `"不是 Windows"`），这一份存在的意义是
// **让包在 Linux 上也能编译**（`gofmt` / `vet` / 金标重放都在 Linux 上跑）。

// errRegistryNotWindows 是本层对"这台机器没有注册表"的如实回答。
var errRegistryNotWindows = errors.New("win: 这台机器不是 Windows（注册表只在 Windows 上存在）")

func systemSetRegistryValues(getenv func(string) string) RegistrySink {
	return func(hive string, key string, values []RegistryValue) error {
		if GateClosedRegistry(getenv) {
			return ErrRegistryGateClosed
		}
		return errRegistryNotWindows
	}
}

func systemDeleteRegistryKey(getenv func(string) string) RegistryDelete {
	return func(hive string, key string) error {
		if GateClosedRegistry(getenv) {
			return ErrRegistryGateClosed
		}
		return errRegistryNotWindows
	}
}

// systemWinregAvailable 在非 Windows 上复刻 `import winreg` 的 ImportError。
func systemWinregAvailable() error { return errRegistryNotWindows }
