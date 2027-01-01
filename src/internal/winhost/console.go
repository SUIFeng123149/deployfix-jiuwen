package winhost

import (
	"os"
	"strings"
	"time"

	"deployfix/src/internal/pyjson"
)

// WindowRow 一个顶层窗口（对应 `_enum_windows` 的一行）。
type WindowRow struct {
	HWND    uintptr
	PID     int
	Class   string
	Title   string
	Visible bool
}

// GuiPrimitives 控制台 / 窗口的平台原语（生产 = 真 Win32；其它平台 = 一律"拿不到"）。
type GuiPrimitives struct {
	ConsoleWindow func() uintptr
	// WindowVisible 窗口当前是否可见（`IsWindowVisible`；"有句柄 ≠ 可见"）。
	WindowVisible func(hwnd uintptr) bool
	// AllocConsole 分配一个控制台（`AllocConsole`；成功返回 true）。
	AllocConsole func() bool
	// HideConsole 把控制台窗口藏起来（`ShowWindow(hwnd, SW_HIDE)`）。
	HideConsole func(hwnd uintptr)
	// EnumerateWindows 枚举本机顶层窗口（`EnumWindows`）。
	EnumerateWindows func() []WindowRow
	// ShowAndForeground 显示并置前一个窗口（`ShowWindow(SW_SHOWNORMAL)` + `SetForegroundWindow`）。
	ShowAndForeground func(hwnd uintptr) bool
}

func ConsoleState(d Deps) *pyjson.Object {
	platform := "posix"
	hasConsole := false
	windowVisible := false
	if NativeWindows(d) {
		platform = "nt"
		gui := d.gui()
		if hwnd := gui.ConsoleWindow(); hwnd != 0 {
			hasConsole = true
			windowVisible = gui.WindowVisible(hwnd)
		}
	}
	return pyjson.NewObjectFrom(
		pyjson.F("platform", platform),
		pyjson.F("frozen", d.Frozen),
		pyjson.F("has_console", hasConsole),
		pyjson.F("window_visible", windowVisible),
	)
}

func EnsureHiddenConsole(d Deps) bool {
	switch strings.TrimSpace(d.environ()["DEPLOYFIX_NO_HIDDEN_CONSOLE"]) {
	case "1", "true", "yes":
		return false
	}
	if !NativeWindows(d) {
		return false
	}
	gui := d.gui()
	if gui.ConsoleWindow() != 0 {
		return false
	}
	if !gui.AllocConsole() {
		return false
	}
	if hwnd := gui.ConsoleWindow(); hwnd != 0 {
		gui.HideConsole(hwnd)
	}
	return true
}

type ShowWindowOptions struct {
	// PID 目标进程（nil = 自己）。
	PID *int
	// Title 精确匹配标题（"" = 不按标题过滤）。
	Title       string
	ClassPrefix *string
	// Timeout 秒（nil = 20）。
	Timeout *float64
	// Interval 秒（nil = 0.4）。
	Interval         *float64
	EnumerateWindows func() []WindowRow
	// ShowWindow 覆盖"显示并置前"（nil = 平台原语）。
	ShowWindow func(hwnd uintptr) bool
	// Sleep / Clock 注入时间（nil = 真睡 / 真单调时钟）。
	Sleep func(seconds float64)
	Clock func() float64
}

func ShowHiddenGUIWindow(d Deps, opts ShowWindowOptions) string {
	enumerate := opts.EnumerateWindows
	if enumerate == nil {
		if !NativeWindows(d) {
			return "unsupported"
		}
		enumerate = d.gui().EnumerateWindows
	}
	show := opts.ShowWindow
	if show == nil {
		show = d.gui().ShowAndForeground
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = func(seconds float64) {
			time.Sleep(time.Duration(seconds * float64(time.Second)))
		}
	}
	clock := opts.Clock
	if clock == nil {
		clock = monotonicSeconds
	}
	pid := d.pid()
	if opts.PID != nil {
		pid = *opts.PID
	}
	classPrefix := "WindowsForms10"
	if opts.ClassPrefix != nil {
		classPrefix = *opts.ClassPrefix
	}
	timeout := 20.0
	if opts.Timeout != nil {
		timeout = *opts.Timeout
	}
	interval := 0.4
	if opts.Interval != nil {
		interval = *opts.Interval
	}
	deadline := clock() + max(0, timeout)
	for {
		for _, row := range enumerate() {
			if row.PID != pid {
				continue
			}
			if classPrefix != "" && !strings.HasPrefix(row.Class, classPrefix) {
				continue
			}
			if opts.Title != "" && row.Title != opts.Title {
				continue
			}
			if row.Visible {
				return "visible"
			}
			if show(row.HWND) {
				return "shown"
			}
			return "no-window"
		}
		if clock() >= deadline {
			return "no-window"
		}
		sleep(max(0.01, interval))
	}
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// processStart 是"单调时钟"的零点（Python 的 `time.monotonic()` 不受改系统时间影响）。
var processStart = time.Now()

func monotonicSeconds() float64 { return time.Since(processStart).Seconds() }

func (d Deps) gui() GuiPrimitives {
	if d.Gui != nil {
		return *d.Gui
	}
	return systemGui()
}

// guiPtr 生产装配用：把平台原语装成指针（`System()` 里显式接上）。
func guiPtr() *GuiPrimitives {
	primitives := systemGui()
	return &primitives
}

func (d Deps) environ() map[string]string {
	if d.Environ == nil {
		return environMap()
	}
	return d.Environ()
}

func (d Deps) pid() int {
	if d.PID == nil {
		return os.Getpid()
	}
	return d.PID()
}

func environMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if name, value, found := strings.Cut(item, "="); found {
			out[name] = value
		}
	}
	return out
}
