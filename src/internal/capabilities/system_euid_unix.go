//go:build !windows

package capabilities

import "os"

func systemEUID() EUIDFunc {
	return func() (int, bool) { return os.Geteuid(), true }
}
