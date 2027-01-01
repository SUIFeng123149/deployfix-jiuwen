//go:build !windows

package engine

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

func gracefulSignal() int { return int(syscall.SIGTERM) }

func forceSignal() int { return int(syscall.SIGKILL) }

func sendSignal(pid int, sig int) {
	_ = syscall.Kill(pid, syscall.Signal(sig))
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if err := process.Signal(syscall.Signal(0)); err != nil {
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
