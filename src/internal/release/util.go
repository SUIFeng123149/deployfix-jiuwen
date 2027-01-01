package release

import (
	"fmt"
	"os"
	"strings"
)

// fmtSscan 是 `fmt.Sscan` 的薄封装（把包名收在一处，便于将来换成更严格的解析）。
func fmtSscan(text string, target *float64) (int, error) { return fmt.Sscan(text, target) }

// osUserHomeDir 是 `os.UserHomeDir` 的薄封装（`Path.home()`）。
func osUserHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func systemErrorType(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case IsGateClosed(err):
		return "GateClosedError"
	case os.IsNotExist(err):
		return "FileNotFoundError"
	case os.IsPermission(err):
		return "PermissionError"
	case os.IsTimeout(err):
		return "TimeoutError"
	}
	return "OSError"
}

func systemWhich(name string) string {
	if strings.TrimSpace(name) == "" {
		return ""
	}
	if strings.ContainsAny(name, `/\`) {
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			return name
		}
		return ""
	}
	path := os.Getenv("PATH")
	for _, dir := range strings.Split(path, string(os.PathListSeparator)) {
		if dir == "" {
			continue
		}
		candidate := joinPath(dir, name)
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Mode().Perm()&0o111 != 0 {
			return candidate
		}
	}
	return ""
}
