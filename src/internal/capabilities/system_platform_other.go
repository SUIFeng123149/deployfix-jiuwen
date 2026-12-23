//go:build !windows

package capabilities

import (
	"os"
	"runtime"
	"strings"
)

// platformRelease 对应 `platform.release()`：Linux 上是内核版本（`uname -r`），
// 从 `/proc/sys/kernel/osrelease` 读（与 `internal/containerenv` 同一个来源）。
//
// darwin 上如实空串：本轮只装配 Windows / Linux（没有 macOS 机器可验），
// 与 `MacVer` 同一条登记（见 system.go 文件头）。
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
