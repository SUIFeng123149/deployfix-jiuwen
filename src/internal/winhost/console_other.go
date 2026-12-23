//go:build !windows

package winhost

// systemGui 非 Windows 上"改不了别的平台的窗口" —— 与参考实现同口径（`native_windows()` 为假时
// `console_state` 只报 posix 形态、`ensure_hidden_console` 返回 false、`show_hidden_gui_window`
// 返回 "unsupported"）。这里给的全是"拿不到"的零值。
func systemGui() GuiPrimitives {
	return GuiPrimitives{
		ConsoleWindow:     func() uintptr { return 0 },
		WindowVisible:     func(uintptr) bool { return false },
		AllocConsole:      func() bool { return false },
		HideConsole:       func(uintptr) {},
		EnumerateWindows:  func() []WindowRow { return []WindowRow{} },
		ShowAndForeground: func(uintptr) bool { return false },
	}
}
