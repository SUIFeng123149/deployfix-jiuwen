package winhost

import (
	"os"
	"strings"
	"time"

	"deployfix/src/internal/pyjson"
)

// ── 控制台 / GUI 原语（§5 清单第三组；三次真机事故的落地处）──────────────────────
//
// 为什么要它们（都是用户报过的真机现象）：
//   - **v0.39.0**「双击 `DeployFix.exe` 后终端一直闪、客户端出来了还在闪」：窗口版产物
//     （PyInstaller `console=False`）自己没有控制台，于是每起一个控制台子进程（`tasklist` /
//     `netstat` / `sc` / `powershell`，而且都在轮询里）Windows 就给它**新建一个控制台窗口**。
//     治法 = 父进程分一个**隐藏**控制台，子进程继承它（`EnsureHiddenConsole`）。
//   - **v0.25.0**「双击后窗口是隐形的」：`.vbs` 隐藏启动 + `STARTUPINFO` 让 GUI 窗口一开始是隐藏的，
//     而"第一次 ShowWindow 之后"再调用才有效 → `ShowHiddenGUIWindow` 在窗口建出来后把它显示出来
//     （本来就可见时**什么都不做**，不抢焦点）。
//
// 纪律：**绝不抛、绝不猜**。拿不到就说拿不到（零值 + 明确原因），一切失败都只是体验问题，
// 不许影响启动。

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
	// ConsoleWindow 本进程的控制台窗口句柄（`GetConsoleWindow`；没有控制台 → 0）。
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

// ConsoleState 本进程的控制台状态（诊断用，**不猜**：直接问 Win32）。
//
// 字段与 Python 的 `console_state()` 一一对应：`platform`（`nt`/`posix`）、`frozen`、
// `has_console`（拿到句柄 ≠ 可见）、`window_visible`。**顺序是契约**（它进诊断包的 `console.json`，
// 逐字节比对）。Go 侧原语不会抛，所以没有 Python 那条 `error` 分支（记录在案的有意差异）。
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

// EnsureHiddenConsole 给**窗口版产物**分配一个隐藏控制台，让之后所有控制台子进程**继承**它。
//
// 两条边界（照抄参考实现）：
//   - **已经有控制台**（命令行里跑，或 `console=True` 的产物）→ 返回 false，**什么都不做**
//     （抢占用户的控制台、或凭空多开一个都是坏事）；
//   - 非 Windows / 分配失败 / 逃生开关打开 → false，**绝不抛**。
//
// 诊断逃生开关：`DEPLOYFIX_NO_HIDDEN_CONSOLE` = `1`/`true`/`yes`（**小写精确匹配**，与参考实现一致）。
func EnsureHiddenConsole(d Deps) bool {
	switch strings.TrimSpace(d.environ()["DEPLOYFIX_NO_HIDDEN_CONSOLE"]) {
	case "1", "true", "yes":
		return false
	}
	if !NativeWindows(d) {
		return false
	}
	gui := d.gui()
	if gui.ConsoleWindow() != 0 { // 已有控制台 → 别动
		return false
	}
	if !gui.AllocConsole() { // 分配失败 → 当作没有
		return false
	}
	if hwnd := gui.ConsoleWindow(); hwnd != 0 {
		gui.HideConsole(hwnd)
	}
	return true
}

// ShowWindowOptions `ShowHiddenGUIWindow` 的入参（nil 指针 = 用参考实现的默认值）。
type ShowWindowOptions struct {
	// PID 目标进程（nil = 自己）。
	PID *int
	// Title 精确匹配标题（"" = 不按标题过滤）。
	Title string
	// ClassPrefix 窗口类名前缀（nil = 参考实现的默认 `WindowsForms10`；`&""` = 不按类名过滤）。
	ClassPrefix *string
	// Timeout 秒（nil = 20）。
	Timeout *float64
	// Interval 秒（nil = 0.4）。
	Interval *float64
	// EnumerateWindows 覆盖窗口枚举（nil = 平台原语；注入时连"不支持"的判断也一起绕过，同参考实现）。
	EnumerateWindows func() []WindowRow
	// ShowWindow 覆盖"显示并置前"（nil = 平台原语）。
	ShowWindow func(hwnd uintptr) bool
	// Sleep / Clock 注入时间（nil = 真睡 / 真单调时钟）。
	Sleep func(seconds float64)
	Clock func() float64
}

// ShowHiddenGUIWindow 把自己（或 `pid`）被 `STARTUPINFO` 藏起来的 GUI 窗口显示出来。
//
// 返回**做了什么**（给日志/诊断用，不抛）：
//   - `"visible"`：窗口本来就可见 → 没动它（不抢焦点）
//   - `"shown"`：窗口是隐藏的 → 已 `ShowWindow(SW_SHOWNORMAL)` + 置前
//   - `"no-window"`：等到 `timeout` 也没等到符合条件的窗口（例如降级去浏览器了）
//   - `"unsupported"`：非原生 Windows（改不了别的平台的窗口）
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

// pid 当前进程号（对应 Python 的 `os.getpid()`；注入点见 `Deps.PID`）。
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
