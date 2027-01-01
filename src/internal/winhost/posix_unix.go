//go:build !windows

package winhost

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func posixAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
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
