//go:build windows

package clientshell

import "syscall"

type windowsForeground struct{}

func systemForeground() ForegroundOps { return windowsForeground{} }

func (windowsForeground) AcquireDLL(name string) {
	// 对应 `ctypes.WinDLL("user32", use_last_error=True)`：懒加载失败时 `call` 里再吞。
	_ = loadUser32(name)
}

func (windowsForeground) ShowWindow(hwnd int, command int) {
	proc := user32Proc("ShowWindow")
	if proc == nil {
		return
	}
	_, _, _ = proc.Call(uintptr(hwnd), uintptr(command))
}

func (windowsForeground) SetForegroundWindow(hwnd int) {
	proc := user32Proc("SetForegroundWindow")
	if proc == nil {
		return
	}
	_, _, _ = proc.Call(uintptr(hwnd))
}

var user32Handle *syscall.LazyDLL

func loadUser32(name string) *syscall.LazyDLL {
	if user32Handle == nil {
		user32Handle = syscall.NewLazyDLL(name + ".dll")
	}
	return user32Handle
}

func user32Proc(name string) *syscall.LazyProc {
	handle := loadUser32("user32")
	if handle == nil {
		return nil
	}
	proc := handle.NewProc(name)
	if proc == nil {
		return nil
	}
	return proc
}
