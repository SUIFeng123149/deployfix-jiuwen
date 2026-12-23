//go:build !windows

package capabilities

import "os"

// systemEUID 对应 `os.geteuid`：POSIX 上有这个属性 → `(值, true)`。
func systemEUID() EUIDFunc {
	return func() (int, bool) { return os.Geteuid(), true }
}
