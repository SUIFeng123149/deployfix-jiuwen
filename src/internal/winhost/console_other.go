//go:build !windows

package winhost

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
