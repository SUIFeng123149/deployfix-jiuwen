package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/hostpath"
)

// 本文件是 `internal/hostpath` 的**薄转发层**（P2 第二十块收口）。
//
// 收口前这里是**第一份**宿主语义 pathlib 代数（`internal/intake` 与 `internal/packaging`
// 各还有一份 —— docs §10.4 第 122 条登记的欠账）。P2 第二十块要给 `internal/tools`
// 写**第四份**，按约定**先收口再写新代码**：实现搬到 `internal/hostpath`（全仓库唯一一份），
// 本包只留转发，导出名（`HostPathStr` / `HostPathParents`）保持不变
// —— 金标重放与 `acceptance/p219` 都按它们做断言。
//
// 参考实现为什么非要这个口径（§10.4 第 90 / 104 / 109 条，三轮踩过四次）见 hostpath 包注释。

// hostPathStr 复刻 `str(Path(p))` 的宿主词法归一。
func hostPathStr(path string) string { return hostpath.Str(path) }

// hostPathName 复刻 `Path(p).name`。
func hostPathName(path string) string {
	if isPosixReplay() {
		return posixName(path)
	}
	return hostpath.Name(path)
}

// hostPathIsAbs 复刻 `Path(p).is_absolute()`。
func hostPathIsAbs(path string) bool {
	if isPosixReplay() {
		return strings.HasPrefix(path, "/")
	}
	return hostpath.IsAbs(path)
}

// hostPathAsPosix 复刻 `Path(p).as_posix()`。
func hostPathAsPosix(path string) string { return hostpath.AsPosix(path) }

// hostPathParent 复刻 `Path(p).parent`。
func hostPathParent(path string) string { return hostpath.Parent(path) }

// hostPathParents 复刻 `Path(p).parents`。
func hostPathParents(path string) []string { return hostpath.Parents(path) }

// hostPathParentsContain 复刻 `project_root in Path(p).parents`。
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

// hostPathParentsContainAny 是上面那条的**多根**版（v0.56.60）：`roots` 里任意一个命中即真。
//
// 单根行为与 `hostPathParentsContain` 逐字一致（同一个判定函数、同一个参数）；
// `roots` 为空 → 假（调用方在 `len(roots) == 0` 时已经跳过整段判定）。
func hostPathParentsContainAny(path string, roots []string) bool {
	for _, root := range roots {
		if hostPathParentsContain(path, root) {
			return true
		}
	}
	return false
}

// HostPathStr 是 `hostPathStr` 的导出入口（验收程序与别的包要对同一份口径做断言用）。
func HostPathStr(path string) string { return hostpath.Str(path) }

// HostPathParents 是 `hostPathParents` 的导出入口（同上）。
func HostPathParents(path string) []string { return hostpath.Parents(path) }

// osPathSeparator 是当前宿主的路径分隔符（`os.sep`）。
var osPathSeparator = filepath.Separator

// isWindowsHost 是"当前宿主是不是原生 Windows"（`PurePath` 的相等口径按它切）。
func isWindowsHost() bool { return runtime.GOOS == "windows" }

// hostGOOS 是 `runtime.GOOS` 的薄封装（`sys.platform` 口径由调用方拼）。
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
