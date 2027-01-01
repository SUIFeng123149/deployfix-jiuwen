//go:build windows

package packaging

func unixAccessExecutable(path string) bool { return false }
