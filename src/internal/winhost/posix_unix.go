//go:build !windows

package winhost

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// POSIX 侧的原语（Python 的 `pid_alive`/`process_command`/`process_created`/`kill_pid` 的
// 非 Windows 分支）。放在 `!windows` 构建标签里：`syscall.Kill` 在 Windows 上不存在。
//
// **这些分支不在金标里**（它们读的是活的机器：`/proc/<pid>`、`/proc/stat`），
// 单测只覆盖"拿不到就降级"的行为。

func posixAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	// 与 Python 的 `os.kill(pid, 0)` 等价：只探测存在性，不真发信号
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return process.Signal(syscall.Signal(0)) == nil
}

func posixCommand(pid int) string {
	if pid <= 0 {
		return ""
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return ""
	}
	first := strings.Split(string(raw), "\x00")[0]
	return first
}

func posixCreated(pid int) (float64, bool) {
	if pid <= 0 {
		return 0, false
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	// comm 里可能有空格/括号 → 从最后一个 ")" 之后切
	text := string(raw)
	index := strings.LastIndex(text, ")")
	if index < 0 {
		return 0, false
	}
	fields := strings.Fields(text[index+1:])
	if len(fields) < 20 {
		return 0, false
	}
	startTicks, err := strconv.ParseFloat(fields[19], 64) // 第 22 项（去掉 comm）
	if err != nil {
		return 0, false
	}
	// `sysconf(SC_CLK_TCK)`：Go 的 syscall 包没导出它，而 Linux 上 USER_HZ **恒为 100**
	// （所有主流架构一致）—— Python 侧读出来的也是 100，所以这里直接写死并在此说明。
	const clockTicks = 100.0
	boot := 0.0
	statRaw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(statRaw), "\n") {
		if strings.HasPrefix(line, "btime ") {
			if value, err := strconv.ParseFloat(strings.Fields(line)[1], 64); err == nil {
				boot = value
			}
			break
		}
	}
	if boot == 0 {
		return 0, false
	}
	return boot + startTicks/clockTicks, true
}

func posixKill(pid int, force bool) bool {
	if pid <= 0 {
		return false
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	attempts := 1
	if force {
		attempts = 20
	}
	for i := 0; i < attempts; i++ {
		if !posixAlive(pid) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	if force {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		return !posixAlive(pid)
	}
	return false
}

func posixMemoryMB() (int, bool, int, bool) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, false, 0, false
	}
	total, free := 0, 0
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total = value / 1024
		case "MemAvailable:":
			free = value / 1024
		}
	}
	return total, total != 0, free, free != 0
}
