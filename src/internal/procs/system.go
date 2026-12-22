package procs

import (
	"time"

	"deployfix/src/internal/winhost"
)

// System 是**生产用**的 `Deps`：四个平台原语与"列进程"都走 `winhost`
// （对应 Python `procs.Deps` 的 `default_factory`：`lambda pid: _wh().pid_alive(pid)` …）。
//
// **为什么必须显式给**（真机验收抓到的缺口）：零值 `Deps{}` 在 `Verdict` 里等于"进程已退出"
// （`if deps.Alive == nil || !deps.Alive(pid) { return "gone" }`）—— 于是没接上平台原语的
// 生产装配会把**每一个**登记进程都当成死人：`StopProject` 报"0 个已停止 / N 个本就已退出"、
// `TrackedProcesses` 返回空表 →「端口归属」全变 unknown、`Status` 永远看不到本项目在跑。
// 这个错**编译通过、单测也过**（金标里原语都是注入的），只有真机装配才暴露 —— 所以本轮把它
// 收口成一个构造器，并在 `deployed.System` 里接上。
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

// foreignProcessList 列本机进程（原生 Windows / interop 才有；其它平台 → `(-1, "")`，
// 于是 `ForeignProcesses` 返回空表 —— 与 Python `_foreign_processes` 的 `is_windows()` 判定一致）。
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
