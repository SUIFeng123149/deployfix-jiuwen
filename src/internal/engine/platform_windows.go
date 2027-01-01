//go:build windows

package engine

import "deployfix/src/internal/winhost"

func gracefulSignal() int { return 0 }

func forceSignal() int { return 0 }

func sendSignal(pid int, sig int) {
	winhost.KillPID(winhost.System(), pid, sig == forceSignal(), true)
}

func pidAlive(pid int) bool {
	return winhost.PidAlive(winhost.System(), pid)
}

func cmdlineOf(pid int) string {
	return winhost.ProcessCommand(winhost.System(), pid)
}
