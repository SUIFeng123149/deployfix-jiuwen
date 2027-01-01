//go:build windows

package winhost

func posixAlive(int) bool                   { return false }
func posixCommand(int) string               { return "" }
func posixCreated(int) (float64, bool)      { return 0, false }
func posixKill(int, bool) bool              { return false }
func posixMemoryMB() (int, bool, int, bool) { return 0, false, 0, false }
