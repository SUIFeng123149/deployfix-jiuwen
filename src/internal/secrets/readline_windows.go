//go:build windows

package secrets

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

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
	defer func() { _ = windows.SetConsoleMode(handle, original) }()
	if err := setEchoEnabled(console, true); err != nil {
		return false, "把回显摆成「开」失败：" + err.Error()
	}
	if on, err := echoEnabled(console); err != nil || !on {
		return false, fmt.Sprintf("摆成「开」之后 ENABLE_ECHO_INPUT 仍是 %v（err=%v）", on, err)
	}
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
