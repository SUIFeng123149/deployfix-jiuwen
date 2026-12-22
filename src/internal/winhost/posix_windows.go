//go:build windows

package winhost

// Windows 上不会走 POSIX 分支（`IsWindows` 恒真），所以这里只放"永不调用"的桩，
// 让同一份上层代码在两个平台都能编译。**真机验收时**只看 Windows 分支（§5 清单）。

func posixAlive(int) bool                   { return false }
func posixCommand(int) string               { return "" }
func posixCreated(int) (float64, bool)      { return 0, false }
func posixKill(int, bool) bool              { return false }
func posixMemoryMB() (int, bool, int, bool) { return 0, false, 0, false }
