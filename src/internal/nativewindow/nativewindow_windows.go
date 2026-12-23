//go:build windows

package nativewindow

// Windows 上的真实现：**唯一** import `github.com/jchv/go-webview2` 的文件。
//
// 线程纪律（Win32 + WebView2 的硬要求，也是这一层最容易写错的地方）：
//
//	窗口必须**创建**并**跑消息循环**在**同一条 OS 线程**上。Go 的 goroutine 会被调度器
//	搬来搬去 ⇒ 必须 `runtime.LockOSThread()` 把这条 goroutine 钉住，然后
//	"建窗 → 跑循环 → 关窗"全在这一条线程上完成。
//
//	而调用方（客户端壳）要的是**非阻塞返回**（形状与 Edge 档的 `WindowOpener` 一致，
//	否则壳那条"先出窗口、引擎在后台起"的流程会死等）。所以这里起一条**独立的钉住线程**：
//
//		go func() { runtime.LockOSThread(); view := new(...); ready <- view; view.Run() }()
//
//	`Start` 等的是 ready（窗口真的出来了），返回后消息循环仍在跑；调用方用 `Wait()` 等它结束。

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

// logName 是这一档的诊断日志（写在 WebView2 的数据目录里，与 profile 同一个父目录）。
//
// 为什么要它：客户端是 `-H=windowsgui`，从资源管理器双击时**没有控制台**，
// `clientshell` 的 `say` 一个字都到不了人眼前（第十九条轨道第五批排查"窗口尺寸不对"时
// 只能靠外部量窗口，多花了一轮）。这一档的每一步（逻辑尺寸 / 系统 DPI / 物理尺寸 / 居中
// 结果 / 失败原因）都落这里。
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
	mu   sync.Mutex
	view webview2.WebView
	hwnd uintptr
	// prevProc 是子类化之前的窗口过程（`SetWindowLongPtrW(GWLP_WNDPROC)` 的返回值）；
	// 0 ⇒ 还没装上子类化（那时 `OnClose` 回 false，如实告诉调用方"拦不住"）。
	prevProc uintptr
	// dataPath 是诊断日志的落点（关窗钩子的每一次裁决都记一行 —— GUI 子系统没有控制台，
	// 真机排查只能靠它）。
	dataPath string
	// closeHook 是"关窗之前"的钩子（v0.56.64 用户第 4 条）；nil ⇒ 照常关。
	closeHook func() bool
	// done 在**消息循环结束那一刻**关上（`Start` 那条钉住的线程里 `view.Run()` 返回之后）。
	//
	// ⚠ 为什么要有它（v0.56.65 修的是 v0.56.64 登记的那个缺陷）：`Wait()` 原先直接再调一次
	// `view.Run()` —— 那条消息循环**已经在 `Start` 的 goroutine 里跑着**了，第二次进循环在
	// "窗口已经销毁"之后**不一定**会返回。真机实测：用户关窗、引擎也确实停了，可客户端进程
	// 还活了一分多钟（`_scratch/round_p3/close_probe.log`）⇒ 现在 `Wait()` 只等这一格信号。
	done chan struct{}
	// doneMark：`done` 已经关过了（`close` 不能来两次）。
	doneMark bool
}

// closeDone 关上"消息循环结束"那一格（重复调用安全；`done` 本身不置 nil —— `Wait()`
// 可能晚于它被调用，那时要立刻返回而不是再进一次消息循环）。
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

// SetHTML 换内容（⓪ 档窗口是我们自己的 ⇒ 真的换，回 true）。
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

// Show 把窗口拿回前台。
//
// ⚠ **最小化过要先 `SW_RESTORE`**（v0.56.178 真机缺陷）：老实现只调 `ShowWindow(SW_SHOW)`，
// 而 `SW_SHOW` 对**最小化**的窗口只是让它"可见但仍最小化"—— 用户从开始菜单双击后看到的是
// 任务栏里一个点了没反应的按钮；从托盘点「打开界面」同样叫不回来（真机日志里那一行是
// `show-window cmd=5 ok=0`，`ok` 是 `ShowWindow` 的返回值 = **调用前的可见状态**，0 只说明
// "之前是藏着的"，不代表这次真把窗口摆出来了）。
//
// 顺序与 `singleinstance_windows.go::ActivateExisting` 一致：先 `SW_RESTORE`（仅当 `IsIconic`），
// 再 `SW_SHOW` 兜底（窗口被 `Hide()` 藏起来时 `SW_RESTORE` 不够），最后请求前台。
func (w *winWindow) Show() bool {
	hwnd := w.HWND()
	if hwnd == 0 {
		return false
	}
	// ⚠ 用 `SW_RESTORE` 而不是 `SW_SHOW`（v0.56.178 真机缺陷）：对**被 STARTUPINFO 藏起来**
	// 或被最小化的 WebView2 窗口，只有 `SW_RESTORE` 才会让 controller 收到可见性变更 ——
	// 只发 `SW_SHOW` 的话窗口"看着是显示着的"，页面却仍是 `visibilityState=hidden` 的全白。
	// `SW_RESTORE` 对已正常显示的窗口是幂等的（等价于激活），不会把最大化窗口缩小。
	w.showWindow(swRestore)
	if iconic, _, _ := procOf("user32.dll", "IsIconic").Call(hwnd); iconic != 0 {
		w.showWindow(swRestore) // 再补一次：最小化态下第一次可能只改了状态没重绘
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

// Wait 等**窗口关掉**（消息循环结束）。
//
// ⚠ 它**不再**自己跑消息循环：那条循环在 `Start` 的 goroutine 里跑着（v0.56.65 修的真机缺陷，
// 见 `winWindow.done` 的注释）。不是 `Start` 建的窗口（拿不到那一格信号）才回落到老形状。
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

// Start 起一个内嵌 WebView2 窗口（线程纪律见文件头）。
//
// 拿不到运行时（`NewWithOptions` 回 nil）⇒ `ErrRuntimeMissing`（调用方落回 Edge 档）。
//
// **尺寸按 DPI 缩放**：加了 PerMonitorV2 清单之后 `CreateWindowEx` 收的是物理像素
// （逻辑 1280×720 在 125% 的屏上要 1600×900，否则窗口比用户预期小一圈）；建完再把它
// **居中到工作区** —— 库的 `Center` 按整屏算，会把窗口往任务栏底下压（S1 实测差 24px）。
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
	// v0.56.178 真机缺陷的现场记录（用户原话：「在windows开始菜单中搜出来的deployfix双击后不
	// 打开页面，手动在托盘打开页面之后也是全白完全不显示页面」）：**根因不在本文件**。
	//
	// 启动器 `DeployFix.vbs` 老模板用 `shell.Run(…, 0, False)`（`SW_HIDE`）起进程 ⇒ 本进程的
	// 首个 `ShowWindow` 被 STARTUPINFO 改写 ⇒ `go-webview2` 在"窗口还不可见"那一刻建了
	// WebView2 controller ⇒ Chromium 认定 `document.visibilityState == "hidden"` 并**永不合成
	// 画面**。进程内怎么补都救不回来（实测两条路都失败：① 垫一个可见窗口先消费 STARTUPINFO；
	// ② 建完窗口再 `SW_SHOW` / `SW_RESTORE`），因为 controller 的可见性判定早已定死。
	// 真正的修法在**启动器模板**（`install/texts.go::clientLauncherVBStemplate` 改成
	// `SW_SHOWNORMAL`）—— 真机验证：同一份 exe，VBS 换样式后 `visibilityState` 从 `hidden`
	// 变 `visible`，界面完整渲染。

	go func() {
		// **钉住这条 OS 线程**：建窗与消息循环必须同线程（见文件头）。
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
		// 居中到**它所在屏**的工作区，并用那块屏的真实 DPI 再校一次尺寸。
		centerOnWorkArea(view.Window(), width, height, systemScale, opts.DataPath)
		// ★ v0.56.178（用户报「开始菜单双击打不开页面，托盘打开也全白」）：**建完窗口自己确认一次可见**。
		//
		// 根因：安装目录里的 `DeployFix.vbs` 用 `shell.Run(..., 0, False)` 起我们 —— 那个 `0` 是
		// `SW_HIDE`，于是本进程的**首个** `ShowWindow` 被 STARTUPINFO 吞掉：库在 `createWindow` 里
		// 调的那一次 `ShowWindow(SW_SHOW)` 只把"本该显示"记下来，窗口实际仍是隐藏的。Windows 的
		// 规矩是"第一次 `ShowWindow` 用 STARTUPINFO 里的 `wShowWindow`" ⇒ 必须**再调一次**才生效。
		// 真机取证（2026-12-03）：VBS 起的那份 `webview` 窗口 `visible=False style=0x4cf0000`，
		// 手工第二次 `ShowWindow(SW_SHOW)` 之后 `visible=True style=0x14cf0000`，页面立刻正常渲染；
		// 而 Chromium 在窗口不可见时 `document.visibilityState == "hidden"`，**不合成画面** ⇒ 全白。
		//
		// 这里放在**同一条窗口线程**上（`LockOSThread` 那条），与建窗同线程，不需要 `Dispatch`。
		// ⚠ 这里必须用 `SW_RESTORE`（9），**不能**用 `SW_SHOW`（5）：真机实测（2026-12-03）
		// 对"被 STARTUPINFO 藏起来的窗口"，`SW_SHOW` 只让它"变可见"，WebView2 的 controller
		// **不会因此收到 visibility 变更** ⇒ 页面 `document.visibilityState` 仍是 `hidden`、
		// 画面全白；而 `SW_RESTORE` 会真的激活并显示，controller 随之收到可见性变更，页面立刻渲染。
		// （早先"托盘叫回来全白"也是同一个原因：`Show()` 那时只发 `SW_SHOW`。）
		if ok, _, _ := procOf("user32.dll", "IsWindowVisible").Call(hwnd); ok == 0 {
			_, _, _ = procOf("user32.dll", "ShowWindow").Call(hwnd, swRestore)
			logf(opts.DataPath, "建窗后窗口是隐藏的（STARTUPINFO 的 SW_HIDE，见 DeployFix.vbs），已用 SW_RESTORE 显示")
		}
		_, _, _ = procOf("user32.dll", "UpdateWindow").Call(hwnd)
		// 关窗拦截面（子类化 `WM_CLOSE`）：**必须在窗口线程上装**（我们就在这条线程上）。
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

// systemDPI 取**系统** DPI（100% = 96）。
//
// 先 `GetDpiForSystem`（Win10 1607+），拿不到退回 `GetDeviceCaps(LOGPIXELSX)`；
// 两个都拿不到 ⇒ 96（与加清单之前的行为一致，**绝不因为 DPI 这件小事起不来窗口**）。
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

// centerOnWorkArea 把窗口摆到它所在显示器**工作区**的中间，尺寸用**那块屏**的 DPI 定。
//
// `logicalWidth/Height` 是**逻辑**尺寸（与屏幕缩放无关的那个量）；`fallbackDPI` 是建窗前
// 用系统 DPI 算出来的那个值（拿不到窗口 DPI 时沿用）。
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

// procOf 惰性拿一个系统 DLL 的过程地址（**拿不到只影响 DPI 精度，不影响窗口能不能起**）。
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

// ── 关窗拦截面（v0.56.64，用户第 4 条：选"彻底退出"时要先画关闭动画）────────────
//
// 做法：`SetWindowLongPtrW(hwnd, GWLP_WNDPROC, 我们的过程)` **子类化**，在 `WM_CLOSE` 上问一句
// `closeHook`：回 false ⇒ 返回 0（这次关窗被吞掉，窗口还在，消息循环继续跑），调用方
// 于是有机会"先画关闭页、停引擎、等它真死"，最后自己 `Close()`；回 true（或没装钩子）⇒
// 交给**原来的**窗口过程（WebView2 自己那套拆窗口的活一步不少）。
//
// 纪律：
//   - **纯 syscall / `x/sys/windows`**（`windows.NewCallback` + `LazyProc.Call`），零 cgo、零新依赖；
//   - 子类化**在窗口线程上装**（`Start` 的那条 `LockOSThread` 线程），与建窗同线程；
//   - 拿不到过程地址 / `SetWindowLongPtrW` 失败 ⇒ `prevProc` 留 0 ⇒ `OnClose` 回 false
//     （如实告诉调用方"这一档拦不住"），**绝不影响窗口能不能用**。

const (
	wmClose = 0x0010
	swHide  = 0
	swShow  = 5
	// swRestore 是 `SW_RESTORE`（9）：把**最小化**的窗口还原成正常大小。
	//
	// 为什么需要它（v0.56.178 真机缺陷）：`ShowWindow(SW_SHOW)` 对最小化的窗口只是
	// "可见但仍最小化" —— 用户从托盘点「打开界面」、或双击开始菜单后二次激活，看到的都是
	// 任务栏里一个点了没反应的按钮。`singleinstance_windows.go` 早就用了 9，
	// 但 `Show()` 这条更常走的路漏了。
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
	// ⚠ 判据只看**返回值**：`LazyProc.Call` 的 `err` 是"这次系统调用之后 `GetLastError()` 非 0"
	// ——很多**成功**的 Win32 调用会留下陈旧的 last-error，拿它当失败会假红（实测踩到：
	// 钩子明明装上了却记成"失败"，于是 `OnClose` 回 false、关窗拦不住）。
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

// closeHookProc 是子类化之后的窗口过程（**跑在窗口线程上**）。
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
