//go:build !windows

package engine

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// POSIX 侧的平台原语（`engine.py` 的 `_graceful_signal` / `_force_signal` / `_signal_pid` /
// `_pid_alive` / `_cmdline` 的非 Windows 分支）。放在 `!windows` 构建标签里：
// `syscall.SIGTERM` / `syscall.Kill` 在 Windows 上不存在。
//
// **这些分支不在金标里**（它们读的是活的机器：`/proc/<pid>`、真信号）；金标与验收走注入的假件。

func gracefulSignal() int { return int(syscall.SIGTERM) }

func forceSignal() int { return int(syscall.SIGKILL) }

func sendSignal(pid int, sig int) {
	_ = syscall.Kill(pid, syscall.Signal(sig))
}

// pidAlive 复刻 `_pid_alive` 的 POSIX 分支：`os.kill(pid, 0)` +
// **`/proc/<pid>/stat` 的僵尸判定**（僵尸进程"父进程未回收"不算存活 —— 否则
// `stop` 会一直以为引擎还在）。
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if err := process.Signal(syscall.Signal(0)); err != nil {
		// 存在但非本用户 → 保守视为存活（与参考实现的 `except PermissionError: return True` 一致）。
		return strings.Contains(err.Error(), "permission")
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	text := string(raw)
	index := strings.LastIndex(text, ")")
	if index < 0 {
		return true
	}
	fields := strings.Fields(text[index+1:])
	if len(fields) == 0 {
		return true
	}
	return fields[0] != "Z"
}

// cmdlineOf 复刻 `_cmdline`：`/proc/<pid>/cmdline` 的 NUL 分段**用空格全拼**（不是只取首个
// token —— 判据是"这个 pid 还与 deployfix 有关吗"）。
func cmdlineOf(pid int) string {
	if pid <= 0 {
		return ""
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return ""
	}
	parts := []string{}
	for _, piece := range strings.Split(string(raw), "\x00") {
		if piece != "" {
			parts = append(parts, piece)
		}
	}
	return strings.Join(parts, " ")
}
