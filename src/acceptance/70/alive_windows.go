//go:build windows

package main

import "deployfix/src/internal/winhost"

// pidAlive 在原生 Windows 上就是产品那条真路（tasklist /FI "PID eq N" /NH）。
func pidAlive(pid int) bool {
	return winhost.PidAlive(winhost.System(), pid)
}
