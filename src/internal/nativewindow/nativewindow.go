// Package nativewindow 是**内嵌 WebView2 的原生窗口**（客户端壳第 ⓪ 档）。
//
// # 为什么有这一层（用户 2026-09-24 拍板换壳）
//
// 客户端壳原来是 Edge 应用模式（`msedge --app=`，`DECISIONS` D45）。用户在真机上连着撞到
// 它管不了的三件事：窗口图标其实取自**页面 favicon**、`--window-size=` 在 Edge 已在跑时
// **被吞掉**（实测 1010x1084）、任务栏与用户的 Edge 共用 profile。换代方案要的是
// "**任务栏、窗口图标、默认尺寸与位置全部归我们**" ⇒ 唯一能做到的是**内嵌渲染**。
//
// 选 `github.com/jchv/go-webview2` 的理由都是实测出来的（第十九条轨道第五批 S1）：
//
//   - **MIT、零 cgo**（`grep 'import "C"'` 零命中）、**能在 Linux 上交叉编**
//     （`CGO_ENABLED=0 GOOS=windows go build` 实测 rc=0）；
//   - `WebView2Loader.dll` 用 `go:embed` **编进 exe**（137,640 B）⇒ 交付物仍是单文件；
//   - 拿不到运行时（缺 WebView2 Runtime）时 `NewWithOptions` **回 nil、不 panic**
//     ⇒ 降级链的挂点天然存在（S1 ⑤ 实测：日志 `WV2=NIL` + 退出码 2）；
//   - 窗口是**我们自己的 Win32 窗口**（类名 `webview`），`Window()` 给 HWND
//     ⇒ 图标 / 尺寸 / 位置 / 以后的托盘与单实例都归我们。
//
// S1 真机实测（`_scratch/round_shell/`，`SHELL_WV2=PASS` 10/10）：
// 窗口 pid=我们自己、class=`webview`、`1280x720`/`1600x900` **按参数精确生效**、
// 居中生效（库按**屏幕**算，不含任务栏）、类图标与 exe 资源图标 **8x8 指纹差异 0%**、
// 无 `WS_EX_TOOLWINDOW`（会进任务栏）、拿不到运行时回 nil。
//
// # 两平台可编译（本项目的硬约束）
//
// `jchv/go-webview2` 的根包带 `//go:build windows` ⇒ **Linux 上 import 它就编译不过**。
// 所以这一层拆成三份：
//
//	nativewindow.go        平台无关：`Options` / `Window` 接口 / `Start` 的**外壳**与错误值；
//	nativewindow_windows.go 真实现（唯一 import 那个模块的文件）；
//	nativewindow_other.go   非 Windows 的 stub：`Start` 回 `ErrUnsupported`。
//
// 于是 `internal/cli` 可以**无条件** import 本包（Linux 上得到"这一档不存在"），
// 而"试原生档失败 ⇒ 落到 Edge 档"这条**判定逻辑能在 Linux CI 上跑假件验**（D45 约束 4）。
package nativewindow

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
)

// ErrUnsupported 是"这一档在当前平台不存在"（非 Windows；或 Windows 上没装 WebView2 Runtime
// 走 `ErrRuntimeMissing`）。**两个错误都是"这一档不可用"**，调用方都该落回下一档。
var ErrUnsupported = errors.New("nativewindow: 这一档只有 Windows 有（内嵌 WebView2）")

// ErrRuntimeMissing 是"机器上没有可用的 WebView2 Runtime"。
//
// 为什么单独一个错误：它和 ErrUnsupported 处置相同（落回 Edge 档），但**日志要说真话** ——
// 前者是"平台没有"，后者是"这台机器缺运行时"（装机时提示用户装 Evergreen Runtime 才是出路）。
var ErrRuntimeMissing = errors.New("nativewindow: 这台机器上没有可用的 WebView2 Runtime")

// DefaultTitle 是窗口标题的缺省（与 Edge 档那一份口径一致）。
const DefaultTitle = "妙手 · DeployFix 部署 Agent"

// Options 是起窗口要的全部输入（**没有隐式读机器**：数据目录、图标 id 都由调用方给）。
type Options struct {
	// Title 窗口标题。
	Title string
	// Width / Height 是**窗口**尺寸（不是客户区）—— 内置 WebView2 的 `CreateWindowExW` 用它。
	Width, Height int
	// Center 是否居中（库按**屏幕**中心算：不含任务栏，也不跟多屏 —— 要更准就自己 SetWindowPos）。
	Center bool
	// IconID 是 exe 资源段里的图标 id（`internal/winres` 造的是 `RT_GROUP_ICON` id **1**）。
	// 0 ⇒ 用系统缺省图标（**不是**我们想要的：任务栏会是白纸图标）。
	IconID uint
	// DataPath 是 WebView2 的**用户数据目录**（相当于浏览器的 profile）。
	//
	// 必须给：不给的话它会写进 exe 旁边的目录（安装根可能只读/会被更新覆盖）。
	// 我们给 `<数据目录>/webview2` —— 与用户自己的 Edge/Chrome **完全隔离**
	// （这正是换壳要解决的一条：不再进用户浏览器的历史与任务栏分组）。
	DataPath string
	// Debug 打开 WebView2 的开发者工具（只在排查时开；缺省关）。
	Debug bool
	// SplashHTML 是**窗口一出来就画**的那一页（引擎还没起来时的加载页）。
	//
	// 为什么在窗口里画而不是再起一个临时服务：内嵌窗口是我们自己的进程，
	// `SetHtml` 一句话就能立刻有画面（Edge 档那套"临时回环服务 + 轮询 /state"是因为
	// 窗口不是我们的，只能靠 HTTP 换页）。
	SplashHTML string
}

// Window 是一个已经起来的原生窗口（**消息循环在它自己的 OS 线程上**）。
type Window interface {
	// Navigate 让窗口去加载一个地址（线程安全：内部派发到窗口线程）。
	Navigate(url string)
	// SetTitle 改标题（同上）。
	SetTitle(title string)
	// SetHTML 把窗口内容换成一段**内联 HTML**（加载页、以及关窗时的
	// "正在关闭引擎…"那一页都用它）。
	//
	// 返回"这一档**真的**换了内容没有"：⓪ 档（我们自己的窗口）回 true；
	// ①/② 档（Edge / 浏览器）窗口不是我们的 ⇒ 回 false，调用方据此**如实记一行**
	// —— 绝不假装画了（`go-lessons.md` 的"响亮"那一族）。
	SetHTML(html string) bool
	// OnClose 装一个**关窗之前**的钩子：`fn` 回 false ⇒ 这次关窗被**拦下**（我们自己接着做，
	// 比如先画"正在关闭引擎…"、停引擎、等它真死，再自己 `Close()`）；回 true ⇒ 照常关。
	// 传 nil ⇒ 摘掉钩子。
	//
	// 返回"这一档**拦得住**关窗没有"：⓪ 档用 `SetWindowLongPtrW(GWLP_WNDPROC)` 子类化拦
	// `WM_CLOSE`（纯 syscall / `x/sys/windows`，无 cgo）⇒ true；①/② 档窗口归 msedge/浏览器
	// ⇒ false，调用方如实记一行并降级（"这一档没有关闭动画"）。
	OnClose(fn func() bool) bool
	// Hide 把窗口收起来（"最小化到托盘"用它）；返回是否真的收了。
	Hide() bool
	// Show 把窗口拿回来并激活；返回是否真的拿了。
	Show() bool
	// Close 关窗（消息循环随之结束）。
	Close()
	// Wait 阻塞到窗口关闭（调用方在进程退出前用它把壳留住）。
	Wait()
	// HWND 是窗口句柄（平台不适用时回 0）—— 托盘 / 单实例 / 精准 SetWindowPos 以后用它。
	HWND() uintptr
	// Backend 是这一步实际走通的档名（进 `session.Window` 与日志）。
	Backend() string
}

// Starter 是"起一个原生窗口"的注入面（生产 = `Start`；单测/验收给假件）。
//
// **返回即"窗口已经出来了"**（内部等 ready 信号），但**消息循环还在后台那条线程上跑** ——
// 调用方要留住窗口就在退出前 `Window.Wait()`。这样形状与 Edge 档的 `WindowOpener`
// （非阻塞）一致，壳那条"先出窗口、引擎在后台起"的流程**一个字都不用改**。
type Starter func(opts Options) (Window, error)

// BackendName 是这一档写进 `session.Window` 的名字（与 Edge 档的 `"edge-app"` 并列）。
const BackendName = "webview2"

// DataPathFor 给 WebView2 的用户数据目录（`<数据目录>/webview2`）。
//
// 放在数据目录里而不是安装根：安装根可能只读、会被更新覆盖；数据目录本来就是用户级可写的，
// 用户要清 profile 也只需要删这一个子目录。
func DataPathFor(home string) string {
	if home == "" {
		return "webview2"
	}
	return filepath.Join(home, "webview2")
}

// Supported 判"这一档在当前平台有没有意义"（编译期事实，不是探测）。
func Supported() bool { return runtime.GOOS == "windows" }

// PhysicalSize 把**逻辑**尺寸换算成**物理像素**。
//
// 为什么要换：加了 `PerMonitorV2` 清单之后（`internal/winres` 里的 `RT_MANIFEST`），
// `CreateWindowEx` 收的宽高是**物理像素** —— 逻辑 1280×720 在 125% 缩放的屏上要 1600×900，
// 否则用户看到的窗口会比以前（位图被拉伸时）小一圈。"逻辑尺寸"才是与屏幕缩放无关的那个量。
//
// 纯函数（不读机器）：Linux CI 上直接判 96/120/144/192 四档。
func PhysicalSize(logicalWidth, logicalHeight int, dpi uint) (int, int) {
	if dpi == 0 {
		dpi = BaseDPI
	}
	return scaleForDPI(logicalWidth, dpi), scaleForDPI(logicalHeight, dpi)
}

// BaseDPI 是 Windows 的基准 DPI（100% 缩放）。
const BaseDPI = 96

func scaleForDPI(value int, dpi uint) int {
	if value <= 0 {
		return 0
	}
	return int(math.Round(float64(value) * float64(dpi) / float64(BaseDPI)))
}

// Describe 给日志用的一句人话（点名是哪一档、为什么不可用）。
func Describe(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrUnsupported):
		return "内嵌 WebView2 窗口这一档只有 Windows 有"
	case errors.Is(err, ErrRuntimeMissing):
		return "这台机器上没有可用的 WebView2 Runtime"
	}
	return fmt.Sprintf("内嵌 WebView2 窗口起不来（%v）", err)
}
