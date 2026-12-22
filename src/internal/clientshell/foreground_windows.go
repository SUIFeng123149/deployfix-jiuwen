//go:build windows

package clientshell

import "syscall"

// Windows 前台化（`_force_foreground` 里 `os.name == "nt"` 那一段）。
//
// 用标准库的 `syscall.NewLazyDLL`（**不引第三方依赖**）：`user32.dll` 的两个调用就是参考
// 实现 `ctypes.WinDLL("user32")` 的对位。
//
// 参考实现写在 `try/except Exception: log.debug(...)` 里（前台失败不影响使用）——
// 所以这里也**绝不抛**：拿不到 DLL / 调用失败都只是静默继续。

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
