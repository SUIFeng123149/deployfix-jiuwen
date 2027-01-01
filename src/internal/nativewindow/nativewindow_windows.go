//go:build windows

package nativewindow

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

const logName = "nativewindow.log"

func logf(dataPath string, format string, args ...any) {
	if dataPath == "" {
		return
	}
	if err := os.MkdirAll(dataPath, 0o755); err != nil {
		return
	}
	file, err := os.OpenFile(filepath.Join(dataPath, logName),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = fmt.Fprintf(file, time.Now().Format("2006-01-02 15:04:05.000 ")+format+"\n", args...)
}

type winWindow struct {
	mu        sync.Mutex
	view      webview2.WebView
	hwnd      uintptr
	prevProc  uintptr
	dataPath  string
	closeHook func() bool
	done      chan struct{}
	// doneMark：`done` 已经关过了（`close` 不能来两次）。
	doneMark bool
}

func (w *winWindow) closeDone() {
	w.mu.Lock()
	done, marked := w.done, w.doneMark
	w.doneMark = true
	w.mu.Unlock()
	if done != nil && !marked {
		close(done)
	}
}

func (w *winWindow) current() webview2.WebView {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.view
}

func (w *winWindow) Navigate(url string) {
	if view := w.current(); view != nil {
		view.Dispatch(func() { view.Navigate(url) })
	}
}

func (w *winWindow) SetTitle(title string) {
	if view := w.current(); view != nil {
		view.Dispatch(func() { view.SetTitle(title) })
	}
}

func (w *winWindow) SetHTML(html string) bool {
	view := w.current()
	if view == nil {
		return false
	}
	view.Dispatch(func() { view.SetHtml(html) })
	w.logLine("set-html %d 字节（关窗页/加载页）", len(html))
	return true
}

// OnClose 装/摘关窗钩子（子类化见 installCloseHook）。
func (w *winWindow) OnClose(fn func() bool) bool {
	w.mu.Lock()
	w.closeHook = fn
	installed := w.prevProc != 0
	w.mu.Unlock()
	if !installed {
		w.logLine("on-close：这一档还没装上子类化（钩子不会被调用）")
	}
	return installed
}

// Hide / Show 收起来 / 拿回来（"最小化到托盘"用）。
func (w *winWindow) Hide() bool { return w.showWindow(swHide) }

func (w *winWindow) Show() bool {
	hwnd := w.HWND()
	if hwnd == 0 {
		return false
	}
	w.showWindow(swRestore)
	if iconic, _, _ := procOf("user32.dll", "IsIconic").Call(hwnd); iconic != 0 {
		w.showWindow(swRestore)
	}
	_, _, _ = procOf("user32.dll", "SetForegroundWindow").Call(hwnd)
	return true
}

func (w *winWindow) showWindow(cmd int) bool {
	hwnd := w.HWND()
	if hwnd == 0 {
		return false
	}
	ok, _, _ := procOf("user32.dll", "ShowWindow").Call(hwnd, uintptr(cmd))
	w.logLine("show-window cmd=%d ok=%d", cmd, ok)
	return true
}

func (w *winWindow) Close() {
	if view := w.current(); view != nil {
		view.Dispatch(func() { view.Destroy() })
	}
}

func (w *winWindow) Wait() {
	w.mu.Lock()
	done := w.done
	w.mu.Unlock()
	if done != nil {
		<-done
		return
	}
	if view := w.current(); view != nil {
		view.Run()
	}
}

func (w *winWindow) HWND() uintptr {
	if view := w.current(); view != nil {
		return uintptr(view.Window())
	}
	return 0
}

func (w *winWindow) Backend() string { return BackendName }

func (w *winWindow) logLine(format string, args ...any) {
	w.mu.Lock()
	path := w.dataPath
	w.mu.Unlock()
	logf(path, format, args...)
}

func Start(opts Options) (Window, error) {
	title := opts.Title
	if title == "" {
		title = DefaultTitle
	}
	width, height := opts.Width, opts.Height
	if width <= 0 {
		width = 1280
	}
	if height <= 0 {
		height = 720
	}
	systemScale := systemDPI()
	physWidth, physHeight := PhysicalSize(width, height, systemScale)
	logf(opts.DataPath, "start 逻辑=%dx%d 系统DPI=%d ⇒ 物理=%dx%d dataPath=%s",
		width, height, systemScale, physWidth, physHeight, opts.DataPath)

	ready := make(chan webview2.WebView, 1)
	window := &winWindow{done: make(chan struct{})}

	go func() {
		runtime.LockOSThread()
		view := webview2.NewWithOptions(webview2.WebViewOptions{
			Debug:     opts.Debug,
			AutoFocus: true,
			DataPath:  opts.DataPath,
			WindowOptions: webview2.WindowOptions{
				Title:  title,
				Width:  uint(physWidth),
				Height: uint(physHeight),
				IconId: opts.IconID,
				Center: true,
			},
		})
		if view == nil {
			logf(opts.DataPath, "WV2=NIL（这台机器上没有可用的 WebView2 Runtime？）")
			ready <- nil
			return
		}
		window.mu.Lock()
		window.view = view
		window.hwnd = uintptr(view.Window())
		window.dataPath = opts.DataPath
		window.mu.Unlock()
		hwnd := uintptr(view.Window())
		logf(opts.DataPath, "created hwnd=0x%x（库按 Center=true 建，下面按工作区校正）", hwnd)
		centerOnWorkArea(view.Window(), width, height, systemScale, opts.DataPath)
		if ok, _, _ := procOf("user32.dll", "IsWindowVisible").Call(hwnd); ok == 0 {
			_, _, _ = procOf("user32.dll", "ShowWindow").Call(hwnd, swRestore)
			logf(opts.DataPath, "建窗后窗口是隐藏的（STARTUPINFO 的 SW_HIDE，见 DeployFix.vbs），已用 SW_RESTORE 显示")
		}
		_, _, _ = procOf("user32.dll", "UpdateWindow").Call(hwnd)
		installCloseHook(window)
		if opts.SplashHTML != "" {
			// 加载页：窗口一出来就有画面（不等引擎起来）。
			view.SetHtml(opts.SplashHTML)
		}
		ready <- view
		logf(opts.DataPath, "消息循环开始（窗口关掉才会返回）")
		view.Run() // 阻塞到窗口关闭
		window.closeDone()
		logf(opts.DataPath, "消息循环结束（窗口关了）")
	}()

	if <-ready == nil {
		return nil, ErrRuntimeMissing
	}
	return window, nil
}

func systemDPI() uint {
	if value, _, _ := procOf("user32.dll", "GetDpiForSystem").Call(); value >= 48 && value <= 960 {
		return uint(value)
	}
	if dc, _, _ := procOf("user32.dll", "GetDC").Call(0); dc != 0 {
		dpi, _, _ := procOf("gdi32.dll", "GetDeviceCaps").Call(dc, logPixelsX)
		_, _, _ = procOf("user32.dll", "ReleaseDC").Call(0, dc)
		if dpi >= 48 && dpi <= 960 {
			return uint(dpi)
		}
	}
	return BaseDPI
}

// logPixelsX 是 `GetDeviceCaps` 的索引（`LOGPIXELSX`）。
const logPixelsX = 88

func centerOnWorkArea(hwnd unsafe.Pointer, logicalWidth, logicalHeight int, fallbackDPI uint,
	dataPath string) {
	handle := uintptr(hwnd)
	if handle == 0 {
		logf(dataPath, "center: hwnd=0（跳过）")
		return
	}
	dpi := fallbackDPI
	if value, _, _ := procOf("user32.dll", "GetDpiForWindow").Call(handle); value >= 48 && value <= 960 {
		dpi = uint(value)
	}
	width, height := PhysicalSize(logicalWidth, logicalHeight, dpi)

	const monitorDefaultToNearest = 2
	monitor, _, _ := procOf("user32.dll", "MonitorFromWindow").Call(handle, monitorDefaultToNearest)
	if monitor == 0 {
		logf(dataPath, "center: MonitorFromWindow=0（跳过，窗口 DPI=%d 尺寸=%dx%d）", dpi, width, height)
		return
	}
	info := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	ok, _, _ := procOf("user32.dll", "GetMonitorInfoW").Call(monitor, uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		logf(dataPath, "center: GetMonitorInfoW=0（跳过，窗口 DPI=%d 尺寸=%dx%d）", dpi, width, height)
		return
	}
	x := int(info.Work.Left) + (int(info.Work.Right-info.Work.Left)-width)/2
	y := int(info.Work.Top) + (int(info.Work.Bottom-info.Work.Top)-height)/2

	const (
		swpNoZOrder   = 0x0004
		swpNoActivate = 0x0010
	)
	set, _, callErr := procOf("user32.dll", "SetWindowPos").Call(handle, 0, uintptr(x), uintptr(y),
		uintptr(width), uintptr(height), swpNoZOrder|swpNoActivate)
	logf(dataPath, "center: 窗口DPI=%d ⇒ %dx%d @(%d,%d) 工作区=(%d,%d)-(%d,%d) SetWindowPos=%d err=%v",
		dpi, width, height, x, y, info.Work.Left, info.Work.Top, info.Work.Right, info.Work.Bottom,
		set, callErr)
}

// monitorInfo 是 `MONITORINFO`（`rcMonitor` + `rcWork` + `dwFlags`）。
type monitorInfo struct {
	Size    uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
}

type winRect struct{ Left, Top, Right, Bottom int32 }

func procOf(dll string, name string) *windows.LazyProc {
	key := dll + "!" + name
	cached, ok := procCache.Load(key)
	if ok {
		return cached.(*windows.LazyProc)
	}
	created := windows.NewLazySystemDLL(dll).NewProc(name)
	actual, _ := procCache.LoadOrStore(key, created)
	return actual.(*windows.LazyProc)
}

var procCache sync.Map

const (
	wmClose   = 0x0010
	swHide    = 0
	swShow    = 5
	swRestore = 9
	// gwlWndProc 是 `GWLP_WNDPROC`（-4）；`uintptr` 下用 `^uintptr(3)` 表示（符号扩展后的 -4）。
	gwlWndProc = ^uintptr(3)
)

// windowByHWND 是子类化过程回查 `*winWindow` 的表（回调只有 4 个整数参数，没地方塞指针）。
var windowByHWND sync.Map

var wndProcCallback = windows.NewCallback(closeHookProc)

func installCloseHook(window *winWindow) {
	hwnd := window.HWND()
	if hwnd == 0 {
		logf(window.dataPath, "install-close-hook: hwnd=0（跳过）")
		return
	}
	prev, _, callErr := procOf("user32.dll", "SetWindowLongPtrW").Call(hwnd, gwlWndProc, wndProcCallback)
	if prev == 0 {
		logf(window.dataPath, "install-close-hook: SetWindowLongPtrW 回的旧过程是 0 ⇒ 这一档拦不住关窗（err=%v）", callErr)
		return
	}
	window.mu.Lock()
	window.prevProc = prev
	window.mu.Unlock()
	windowByHWND.Store(hwnd, window)
	logf(window.dataPath, "install-close-hook: 装上了（hwnd=0x%x prev=0x%x err=%v）", hwnd, prev, callErr)
}

func closeHookProc(hwnd uintptr, msg uint32, wparam uintptr, lparam uintptr) uintptr {
	prev := uintptr(0)
	if value, ok := windowByHWND.Load(hwnd); ok {
		window := value.(*winWindow)
		if msg == wmClose {
			window.mu.Lock()
			hook := window.closeHook
			prev = window.prevProc
			window.mu.Unlock()
			if hook != nil && !hook() {
				window.logLine("WM_CLOSE 被拦下（钩子回 false）：先做收尾，窗口留着")
				return 0
			}
			window.logLine("WM_CLOSE 放行（没有钩子或钩子回 true）")
		}
		if prev == 0 {
			window.mu.Lock()
			prev = window.prevProc
			window.mu.Unlock()
		}
	}
	if prev != 0 {
		ret, _, _ := procOf("user32.dll", "CallWindowProcW").Call(prev, hwnd, uintptr(msg), wparam, lparam)
		return ret
	}
	ret, _, _ := procOf("user32.dll", "DefWindowProcW").Call(hwnd, uintptr(msg), wparam, lparam)
	return ret
}
