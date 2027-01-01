package procs

import (
	"time"

	"deployfix/src/internal/winhost"
)

func System() Deps {
	wh := winhost.System()
	return Deps{
		Alive:   func(pid int) bool { return winhost.PidAlive(wh, pid) },
		Command: func(pid int) string { return winhost.ProcessCommand(wh, pid) },
		Created: func(pid int) (float64, bool) { return winhost.ProcessCreated(wh, pid) },
		Kill:    func(pid int) bool { return winhost.KillPID(wh, pid, true, true) },
		RunCIM:  func() (int, string) { return foreignProcessList(wh) },
	}
}

func foreignProcessList(wh winhost.Deps) (int, string) {
	if !winhost.IsWindows(wh) {
		return -1, ""
	}
	return winhost.RunWindows(wh, []string{
		"powershell", "-NoProfile", "-NonInteractive", "-Command",
		"Get-CimInstance Win32_Process | " +
			"Select-Object ProcessId,ParentProcessId,Name,CommandLine | " +
			"ConvertTo-Json -Compress",
	}, 40*time.Second)
}
