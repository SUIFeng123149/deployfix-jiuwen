//go:build windows

package winhost

import (
	"syscall"
	"unsafe"
)

// 真 Win32 原语（对应 Python 侧 ctypes 的 `kernel32`/`user32` 调用）。
// **不引新依赖**：全部走 `syscall.NewLazyDLL`。
const (
	swHide       = 0 // SW_HIDE
	swShowNormal = 1 // SW_SHOWNORMAL
	maxTitleLen  = 512
	maxClassLen  = 256
)

var (
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	user32               = syscall.NewLazyDLL("user32.dll")
	procGetConsoleWindow = kernel32.NewProc("GetConsoleWindow")
	procAllocConsole     = kernel32.NewProc("AllocConsole")
	procIsWindowVisible  = user32.NewProc("IsWindowVisible")
	procShowWindow       = user32.NewProc("ShowWindow")
	procSetForeground    = user32.NewProc("SetForegroundWindow")
	procEnumWindows      = user32.NewProc("EnumWindows")
	procGetWindowPID     = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowTextW   = user32.NewProc("GetWindowTextW")
	procGetClassNameW    = user32.NewProc("GetClassNameW")
)

// systemGui 生产用平台原语。
func systemGui() GuiPrimitives {
	return GuiPrimitives{
		ConsoleWindow:     consoleWindow,
		WindowVisible:     windowVisible,
		AllocConsole:      allocConsole,
		HideConsole:       func(hwnd uintptr) { showWindow(hwnd, swHide) },
		EnumerateWindows:  enumerateWindows,
		ShowAndForeground: showAndForeground,
	}
}

func consoleWindow() uintptr {
	handle, _, _ := procGetConsoleWindow.Call()
	return handle
}

func windowVisible(hwnd uintptr) bool {
	visible, _, _ := procIsWindowVisible.Call(hwnd)
	return visible != 0
}

func allocConsole() bool {
	ok, _, _ := procAllocConsole.Call()
	return ok != 0
}

func showWindow(hwnd uintptr, command int) bool {
	ok, _, _ := procShowWindow.Call(hwnd, uintptr(command))
	return ok != 0
}

// showAndForeground 显示并置前（`ShowWindow(SW_SHOWNORMAL)` + `SetForegroundWindow`）。
func showAndForeground(hwnd uintptr) bool {
	showWindow(hwnd, swShowNormal)
	_, _, _ = procSetForeground.Call(hwnd)
	return true
}

// enumerateWindows 枚举本机顶层窗口：`[{hwnd, pid, cls, title, visible}]`。
//
// 拿不到就返回空表（**绝不抛**）—— 窗口列表只是诊断/体验用，不该把启动带崩。
func enumerateWindows() []WindowRow {
	rows := []WindowRow{}
	callback := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var pid uint32
		pidPtr := unsafe.Pointer(&pid)
		_, _, _ = procGetWindowPID.Call(hwnd, uintptr(pidPtr))

		title := make([]uint16, maxTitleLen)
		titlePtr := unsafe.Pointer(&title[0])
		_, _, _ = procGetWindowTextW.Call(hwnd, uintptr(titlePtr), uintptr(maxTitleLen))

		class := make([]uint16, maxClassLen)
		classPtr := unsafe.Pointer(&class[0])
		_, _, _ = procGetClassNameW.Call(hwnd, uintptr(classPtr), uintptr(maxClassLen))

		rows = append(rows, WindowRow{
			HWND:    hwnd,
			PID:     int(pid),
			Class:   syscall.UTF16ToString(class),
			Title:   syscall.UTF16ToString(title),
			Visible: windowVisible(hwnd),
		})
		return 1 // 继续枚举
	})
	_, _, _ = procEnumWindows.Call(callback, 0)
	return rows
}
