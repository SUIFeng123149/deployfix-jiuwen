package release

import (
	"fmt"
	"os"
	"strings"
)

// 这一份是**没有别处可复用的极小工具**（别在这里堆判据）。
//
// 判据一概不在这里：平台词表在 `internal/artifacts`、路径词法在 `internal/hostpath`、
// 数据目录在 `internal/config`、子进程在 `internal/proc`。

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

// systemErrorType 复刻 `type(exc).__name__`（**生产实现**）。
//
// 为什么要一条缝而不是在业务层猜：参考实现把异常类名**写进了展示给用户的文案**
// （`下载失败：{type(exc).__name__}: {exc}`），而 Go 的 error 没有"类名"这个概念 ——
// 在本层硬猜（按 error 文本猜 `ConnectError` / `FileNotFoundError`）就是造一条
// 参考实现里不存在的判据。所以它是一个**注入点**：生产实现给 Go 侧最接近的
// 归类名，金标/验收注入**参考实现真正会给出的那个类名**。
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

// systemWhich 复刻 `shutil.which(name)`：从 `PATH` 里找可执行文件。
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
