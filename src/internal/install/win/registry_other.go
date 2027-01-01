//go:build !windows

package win

import "errors"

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

func systemWinregAvailable() error { return errRegistryNotWindows }
