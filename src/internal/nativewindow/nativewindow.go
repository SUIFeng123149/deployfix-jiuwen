package nativewindow

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
)

var ErrUnsupported = errors.New("nativewindow: 这一档只有 Windows 有（内嵌 WebView2）")

var ErrRuntimeMissing = errors.New("nativewindow: 这台机器上没有可用的 WebView2 Runtime")

const DefaultTitle = "妙手 · DeployFix 部署 Agent"

type Options struct {
	// Title 窗口标题。
	Title         string
	Width, Height int
	Center        bool
	IconID        uint
	DataPath      string
	// Debug 打开 WebView2 的开发者工具（只在排查时开；缺省关）。
	Debug      bool
	SplashHTML string
}

type Window interface {
	// Navigate 让窗口去加载一个地址（线程安全：内部派发到窗口线程）。
	Navigate(url string)
	// SetTitle 改标题（同上）。
	SetTitle(title string)
	SetHTML(html string) bool
	OnClose(fn func() bool) bool
	// Hide 把窗口收起来（"最小化到托盘"用它）；返回是否真的收了。
	Hide() bool
	// Show 把窗口拿回来并激活；返回是否真的拿了。
	Show() bool
	// Close 关窗（消息循环随之结束）。
	Close()
	// Wait 阻塞到窗口关闭（调用方在进程退出前用它把壳留住）。
	Wait()
	HWND() uintptr
	// Backend 是这一步实际走通的档名（进 `session.Window` 与日志）。
	Backend() string
}

type Starter func(opts Options) (Window, error)

// BackendName 是这一档写进 `session.Window` 的名字（与 Edge 档的 `"edge-app"` 并列）。
const BackendName = "webview2"

func DataPathFor(home string) string {
	if home == "" {
		return "webview2"
	}
	return filepath.Join(home, "webview2")
}

// Supported 判"这一档在当前平台有没有意义"（编译期事实，不是探测）。
func Supported() bool { return runtime.GOOS == "windows" }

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
