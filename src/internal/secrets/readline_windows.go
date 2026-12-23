//go:build windows

package secrets

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// Windows 那一半：终端判定 + 关回显（控制台模式）+ "一次真机自证"。
//
// 走 `golang.org/x/sys/windows` 的 `GetConsoleMode` / `SetConsoleMode`（**不手搓
// `kernel32` 的 LazyDLL**）：`golang.org/x/sys` 在 `go.mod` 里**本就是直接依赖**
//（`internal/install/desktop_windows.go` 已在用它）⇒ 不引新依赖、不动 `go.mod`。
//
// 关掉的是 `ENABLE_ECHO_INPUT` 这一个位（用户敲的字符不再回显到控制台）；
// 保留 `ENABLE_LINE_INPUT`（按住一次读一整行，读原语就是按行读的）与
// `ENABLE_PROCESSED_INPUT`（Ctrl-C 仍按系统语义走）。读完**把原样那份模式设回来**
//（不是"再把回显打开" —— 原始状态可能本来就关着）。

// isTerminalFile 这个文件是不是控制台（`GetConsoleMode` 成功 = 是）。
func isTerminalFile(file *os.File) bool {
	if file == nil {
		return false
	}
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(file.Fd()), &mode) == nil
}

// echoEnabled 现在这个控制台上回显是开着的吗（自证 / 测试用）。
func echoEnabled(file *os.File) (bool, error) {
	var mode uint32
	if err := windows.GetConsoleMode(windows.Handle(file.Fd()), &mode); err != nil {
		return false, err
	}
	return mode&windows.ENABLE_ECHO_INPUT != 0, nil
}

// setEchoEnabled 把回显设成**指定状态**（自证用：先把回显摆到已知状态，"关掉它"才可观测）。
//
// ⚠ Windows 的一条硬规矩（2026-09-22 真机实测抓到）：**打开 `ENABLE_ECHO_INPUT`
// 要求 `ENABLE_LINE_INPUT` 也是开的** —— 否则 `SetConsoleMode` 直接回
// `ERROR_INVALID_PARAMETER`（"The parameter is incorrect."）。而 PSReadLine / 管道里的
// 父进程常把控制台留在"行输入关 + 回显关"的原始模式 ⇒ 只置 ECHO 那一位会失败。
// 所以"摆成开"时两位一起置；**恢复走的是原样那份模式**（见 `disableEcho` 与
// `EchoRoundTrip` 的 `defer`），不会把控制台留在被改过的状态。
func setEchoEnabled(file *os.File, enabled bool) error {
	handle := windows.Handle(file.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(handle, &mode); err != nil {
		return err
	}
	if enabled {
		mode |= windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT
	} else {
		mode &^= windows.ENABLE_ECHO_INPUT
	}
	return windows.SetConsoleMode(handle, mode)
}

// disableEcho 关掉这个控制台上的回显，返回**恢复函数**（把原样那份模式设回来）。
func disableEcho(file *os.File) (func() error, error) {
	handle := windows.Handle(file.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(handle, &mode); err != nil {
		return nil, err
	}
	hidden := mode &^ windows.ENABLE_ECHO_INPUT
	if err := windows.SetConsoleMode(handle, hidden); err != nil {
		return nil, err
	}
	return func() error { return windows.SetConsoleMode(handle, mode) }, nil
}

// openPTY Windows 上没有 `/dev/ptmx`；「真终端」= 控制台，用 `CONIN$` 打开。
//
// 为什么不是直接用 `os.Stdin`：`go test` / 验收跑起来时 stdin 常常是**重定向过的**
// （管道 / NUL），而 `CONIN$` 只要进程**挂着控制台**就一定能打开 ⇒ 这样"回显自证"
// 不必依赖"调用者恰好把 stdin 接在终端上"。
// `master` 那一半在 Windows 上不存在（返回 nil）：调用方只用到 `slave`。
func openPTY() (*os.File, *os.File, error) {
	name, err := windows.UTF16PtrFromString("CONIN$")
	if err != nil {
		return nil, nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("打不开控制台输入（CONIN$）：%w", err)
	}
	console := os.NewFile(uintptr(handle), "CONIN$")
	return nil, console, nil
}

// EchoRoundTrip 是"回显真的关得掉、也真的恢复得回来"的**一次真机自证**（Windows 半）。
//
// 走 `CONIN$`：只要进程挂着控制台就做得了 —— 它**不依赖** stdin 是不是终端
// （`go test` 与验收里 stdin 往往是重定向的）。
//
// 四步（**不看调用者的初始状态** ⇒ 自动化环境里也做得了；第一版要求"初始必须是开的"，
// 而验收跑在 PowerShell 管道里时父进程可能已经把控制台留在"关"的状态 ⇒ 那一版只能报 WARN）：
//
//	① 记下**原样**那份控制台模式；② 把回显摆到**已知的"开"**；
//	③ `disableEcho` ⇒ 查：`ENABLE_ECHO_INPUT` 必须是 0；再恢复 ⇒ 查：必须是 1；
//	④ 无论如何把**原样**那份模式设回去。
//
// 返回值：`ok=false` + `detail` 说明"这一环境做不了自证"（**不是**被测代码错）。
func EchoRoundTrip() (bool, string) {
	master, console, err := openPTY()
	if err != nil {
		return false, err.Error()
	}
	_ = master // Windows 上没有 master 那一半（见 openPTY 的说明）
	defer func() { _ = console.Close() }()
	if !isTerminalFile(console) {
		return false, "CONIN$ 没有被认成控制台（GetConsoleMode 失败）"
	}
	handle := windows.Handle(console.Fd())
	var original uint32
	if err := windows.GetConsoleMode(handle, &original); err != nil {
		return false, "读不到初始控制台模式：" + err.Error()
	}
	// ④ 无论如何把原样那份设回去。
	defer func() { _ = windows.SetConsoleMode(handle, original) }()
	// ② 已知状态：开。
	if err := setEchoEnabled(console, true); err != nil {
		return false, "把回显摆成「开」失败：" + err.Error()
	}
	if on, err := echoEnabled(console); err != nil || !on {
		return false, fmt.Sprintf("摆成「开」之后 ENABLE_ECHO_INPUT 仍是 %v（err=%v）", on, err)
	}
	// ③ 关 → 查 → 恢复 → 查。
	restore, err := disableEcho(console)
	if err != nil {
		return false, "关回显失败：" + err.Error()
	}
	during, duringErr := echoEnabled(console)
	if duringErr != nil || during {
		_ = restore()
		return false, fmt.Sprintf("关回显**没生效**（ENABLE_ECHO_INPUT 仍为 %v，err=%v）",
			during, duringErr)
	}
	if err := restore(); err != nil {
		return false, "恢复回显失败：" + err.Error()
	}
	after, err := echoEnabled(console)
	if err != nil || !after {
		return false, fmt.Sprintf("恢复回显**没生效**（ENABLE_ECHO_INPUT 为 %v，err=%v）", after, err)
	}
	return true, "真控制台（CONIN$）上：摆到「开」→ 关掉 → 恢复，再还原最初那份控制台模式"
}
