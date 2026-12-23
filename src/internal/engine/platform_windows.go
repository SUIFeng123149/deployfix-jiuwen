//go:build windows

package engine

import "deployfix/src/internal/winhost"

// Windows 侧的平台原语（`engine.py` 的 Windows 分支）。
//
// 两条真机教训直接写在这里（§10.4 第 55 条那类事故的姊妹）：
//
//   - **`signal.SIGTERM` / `signal.SIGKILL` 在 Windows 上不存在**（v0.31.0 实测：
//     `DeployFix.exe engine stop` 直接崩在 `AttributeError`，引擎没停、engine.json 还留着，
//     下一次 `start` 以为引擎还在）。参考实现因此返回 `0` 占位，再由 `_signal_pid` 转成
//     `taskkill` —— 这里逐字照抄。
//   - **`os.kill(pid, 0)` 在 Windows 上不是存活探测**（只支持 `CTRL_C_EVENT` /
//     `CTRL_BREAK_EVENT`，传 `0` 抛 `OSError: [WinError 87]`），所以存活判定走
//     `winhost.PidAlive`（`tasklist`）。
//
// **有意差异**：参考实现的 `_cmdline` 无条件读 `/proc/<pid>/cmdline` —— 那在 Windows 上
// 永远读不到，于是"防 pid 复用误杀"那把锁在 Windows 上**从来没生效过**（v0.56.42 / v0.56.54
// 同一类"静默失效"）。Go 侧改用 `winhost.ProcessCommand`（CIM 拿命令行），把锁真正扣上；
// 取不到时仍回 `""`（保守跳过，不误杀）—— 这条差异只收紧安全性，不改任何用户可见文案。
func gracefulSignal() int { return 0 }

func forceSignal() int { return 0 }

func sendSignal(pid int, sig int) {
	// Windows 上无法区分优雅/强制（参考实现自己的注释原话），统一 `taskkill /T /F`。
	winhost.KillPID(winhost.System(), pid, sig == forceSignal(), true)
}

func pidAlive(pid int) bool {
	return winhost.PidAlive(winhost.System(), pid)
}

func cmdlineOf(pid int) string {
	return winhost.ProcessCommand(winhost.System(), pid)
}
