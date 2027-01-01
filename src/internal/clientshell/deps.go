package clientshell

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

type Window interface {
	// OnTop 对应 `window.on_top = True/False`（短暂置顶 / 取消置顶）。
	OnTop(value bool)
	// Show 对应 `window.show()`（已显示也算幂等）。
	Show()
	Restore()
	// LoadURL 对应 `window.load_url(url)`。
	LoadURL(url string)
	// Resize 对应 `window.resize(width, height)`。
	Resize(width int, height int)
	// EvaluateJS 对应 `window.evaluate_js(script)`。
	EvaluateJS(script string)
	// HWND 对应 `getattr(window, "hwnd", None) or 0`（Windows 前台化要用）。
	HWND() int
}

type WebviewOps interface {
	Available() bool
	// CreateWindow 对应 `webview.create_window(title, html=…, width=…, height=…, min_size=…)`。
	CreateWindow(title string, width int, height int, minWidth int, minHeight int) (Window, error)
	// Start 对应 `webview.start()`（阻塞到窗口关闭）。
	Start()
}

// ThreadHandle 是一次后台线程（`threading.Thread(...).start()` 的返回值用到的 `join`）。
type ThreadHandle interface {
	// Join 对应 `thread.join(timeout)`。
	Join(timeout float64)
}

type ThreadStarter func(name string, arg string, run func()) ThreadHandle

// WinhostOps 对应 `deployfix.winhost` 里被壳用到的那三个名字。
type WinhostOps interface {
	// EnsureHiddenConsole 对应 `winhost.ensure_hidden_console()`。
	EnsureHiddenConsole()
	// ShowHiddenGUIWindow 对应 `winhost.show_hidden_gui_window(title=…)`。
	ShowHiddenGUIWindow(title string)
	NativeWindows() bool
}

// BrowserOpener 对应 `webbrowser.open(url)`：返回"起没起来"。
type BrowserOpener func(url string) (bool, error)

// WindowOpenRequest 是一次"打开原生窗"的请求（`opener(url, title, ready=…, log_hint=…)`）。
type WindowOpenRequest struct {
	URL     string
	Title   string
	Ready   func() bool
	LogHint string
}

type WindowOpener func(request WindowOpenRequest) (string, error)

// ForegroundOps 是 Windows 前台化的三个原语（`ctypes.WinDLL("user32")` + 两个调用）。
type ForegroundOps interface {
	// AcquireDLL 对应 `ctypes.WinDLL("user32", use_last_error=True)`（取 DLL 句柄）。
	AcquireDLL(name string)
	// ShowWindow 对应 `user32.ShowWindow(hwnd, 5)`（SW_SHOW）。
	ShowWindow(hwnd int, command int)
	// SetForegroundWindow 对应 `user32.SetForegroundWindow(hwnd)`。
	SetForegroundWindow(hwnd int)
}

type ClockOps interface {
	Monotonic() float64
	Sleep(seconds float64)
}

// HTTPProbeFunc 对应 `urllib.request.urlopen(url, timeout=…)`：返回状态码与前 200 字节。
type HTTPProbeFunc func(url string, timeout float64) (int, []byte, error)

// EngineInfo 是引擎给壳的连接信息（`engine.start()` 的返回值里那两个字段）。
type EngineInfo interface {
	BaseURL() string
	Token() string
}

type EngineStarter func(config map[string]any) (EngineInfo, error)

// EngineStopFunc 对应 `deployfix.engine.stop`。
type EngineStopFunc func(config map[string]any) (bool, error)

// CapabilitiesBuilder 对应 `deployfix.capabilities.build_capabilities`。
type CapabilitiesBuilder func(config map[string]any) (map[string]any, error)

// UpdateChecker 对应 `deployfix.release.check_update`。
type UpdateChecker func(config map[string]any) (any, error)

// TrayRunner 对应 `pystray`（可选依赖；装了才有托盘菜单）。
type TrayRunner func(session *Session, shell *Shell, block bool) (bool, error)

// ConfigLoader 对应 `deployfix.config.load_config`。
type ConfigLoader func() (map[string]any, error)

type Deps struct {
	Threads      ThreadStarter
	Webview      WebviewOps
	Winhost      WinhostOps
	Browser      BrowserOpener
	Foreground   ForegroundOps
	Clock        ClockOps
	HTTPProbe    HTTPProbeFunc
	EngineStart  EngineStarter
	EngineStop   EngineStopFunc
	Capabilities CapabilitiesBuilder
	UpdateCheck  UpdateChecker
	Tray         TrayRunner
	ConfigLoader ConfigLoader
	// OSName 对应 `os.name`（`_force_foreground` 的 Windows 分支判据）。
	OSName  func() string
	GateEnv func(string) string
}

// InjectionPointCount 是这一层的注入点个数（装配守卫按它对账）。
func InjectionPointCount() int { return 15 }

func (d Deps) Require() {
	missing := []string{}
	check := func(name string, present bool) {
		if !present {
			missing = append(missing, name)
		}
	}
	check("Threads", d.Threads != nil)
	check("Webview", d.Webview != nil)
	check("Winhost", d.Winhost != nil)
	check("Browser", d.Browser != nil)
	check("Foreground", d.Foreground != nil)
	check("Clock", d.Clock != nil)
	check("HTTPProbe", d.HTTPProbe != nil)
	check("EngineStart", d.EngineStart != nil)
	check("EngineStop", d.EngineStop != nil)
	check("Capabilities", d.Capabilities != nil)
	check("UpdateCheck", d.UpdateCheck != nil)
	check("Tray", d.Tray != nil)
	check("ConfigLoader", d.ConfigLoader != nil)
	check("OSName", d.OSName != nil)
	check("GateEnv", d.GateEnv != nil)
	if len(missing) > 0 {
		panic("clientshell: 缺少注入点 " + strings.Join(missing, "、") +
			"（缺一个都会给出「看着像成功」的假结论，见 docs/go-architecture.md §10.4 第 33/43 条）")
	}
}

func pyValue(value any, key string) any {
	switch typed := value.(type) {
	case map[string]any:
		if item, present := typed[key]; present {
			return item
		}
		return nil
	case *pyjson.Object:
		if typed == nil {
			return nil
		}
		item, _ := typed.Get(key)
		return item
	}
	return nil
}

func isPythonDict(value any) bool {
	switch value.(type) {
	case map[string]any, *pyjson.Object:
		return true
	}
	return false
}

func pyList(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	case []string:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	}
	return nil
}

func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case json.Number:
		return typed.String()
	case float64:
		return pyjson.FormatFloat(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	}
	return fmt.Sprint(value)
}

func pyTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case json.Number:
		if number, err := typed.Float64(); err == nil {
			return number != 0
		}
		return true
	case float64:
		return typed != 0
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	case *pyjson.Object:
		return typed != nil && typed.Len() > 0
	}
	return true
}

func pyRepr(text string) string {
	var builder strings.Builder
	builder.WriteByte('\'')
	for _, char := range text {
		switch char {
		case '\\':
			builder.WriteString(`\\`)
		case '\'':
			builder.WriteString(`\'`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			builder.WriteRune(char)
		}
	}
	builder.WriteByte('\'')
	return builder.String()
}
