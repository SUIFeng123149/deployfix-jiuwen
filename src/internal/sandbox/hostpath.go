package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/hostpath"
)

func hostPathStr(path string) string { return hostpath.Str(path) }

func hostPathName(path string) string {
	if isPosixReplay() {
		return posixName(path)
	}
	return hostpath.Name(path)
}

func hostPathIsAbs(path string) bool {
	if isPosixReplay() {
		return strings.HasPrefix(path, "/")
	}
	return hostpath.IsAbs(path)
}

func hostPathAsPosix(path string) string { return hostpath.AsPosix(path) }

func hostPathParent(path string) string { return hostpath.Parent(path) }

func hostPathParents(path string) []string { return hostpath.Parents(path) }

func hostPathParentsContain(path string, root string) bool {
	if isPosixReplay() {
		for _, parent := range posixParents(path) {
			if parent == root {
				return true
			}
		}
		return false
	}
	return hostpath.ParentsContain(path, root)
}

func hostPathParentsContainAny(path string, roots []string) bool {
	for _, root := range roots {
		if hostPathParentsContain(path, root) {
			return true
		}
	}
	return false
}

func HostPathStr(path string) string { return hostpath.Str(path) }

// HostPathParents 是 `hostPathParents` 的导出入口（同上）。
func HostPathParents(path string) []string { return hostpath.Parents(path) }

// osPathSeparator 是当前宿主的路径分隔符（`os.sep`）。
var osPathSeparator = filepath.Separator

func isWindowsHost() bool { return runtime.GOOS == "windows" }

func hostGOOS() string { return runtime.GOOS }

func isPosixReplay() bool {
	return runtime.GOOS == "windows" &&
		os.Getenv("DEPLOYFIX_HOSTPATH_POSIX_TEST") == "1"
}

func posixName(path string) string {
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		return ""
	}
	if index := strings.LastIndex(trimmed, "/"); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}

func posixParents(path string) []string {
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		return nil
	}
	var parents []string
	for {
		index := strings.LastIndex(trimmed, "/")
		if index < 0 {
			break
		}
		parent := trimmed[:index]
		if parent == "" {
			parent = "/"
		}
		parents = append(parents, parent)
		if parent == "/" {
			break
		}
		trimmed = parent
	}
	return parents
}
