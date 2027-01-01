//go:build !windows

package capabilities

import (
	"os"
	"runtime"
	"strings"
)

func platformRelease() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	raw, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// platformWin32Ver 非 Windows 恒空（`platform.win32_ver()` 在别的平台上给空元组）。
func platformWin32Ver() []string { return []string{} }
