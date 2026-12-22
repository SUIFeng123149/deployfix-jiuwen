package clientshell

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// 这一文件是**注入面**（`Deps`）与值语义助手。
//
// 注入面逐项对应 `client.py` 里的"读机器 / 起子进程 / 出网 / 读时钟"的模块级名字
// （文件头那张表）；`Require()` 缺哪个**点名哪个** panic —— 缺一个都会给出"看着像成功"
// 的假结论（docs/dev/go-architecture.md §10.4 第 33/43 条）。

// Window 是一次原生窗口（`webview.create_window(...)` 的返回值）。
//
// 方法**不返回 error**：参考实现里这些调用全在 `contextlib.suppress(Exception)` 里
// （窗口没了不该把壳带崩）—— 所以 Go 侧把它们做成"尽力而为"的 void 原语。
type Window interface {
	// OnTop 对应 `window.on_top = True/False`（短暂置顶 / 取消置顶）。
	OnTop(value bool)
	// Show 对应 `window.show()`（已显示也算幂等）。
	Show()
	// Restore 对应 `window.restore()`（若被最小化 → 还原）。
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

// WebviewOps 是 `import webview` 那一层（**可选依赖**）。
type WebviewOps interface {
	// Available 对应"`import webview` 成功了吗"（失败 → 第 ① 档直接跳过）。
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

// ThreadStarter 对应 `threading.Thread(target=…, name=…, daemon=True).start()`。
//
// `arg` 是 `kwargs` 里那一个会被记账的字段（`_ensure_window_shown` 传的是窗口 title；
// 其余线程传空串）—— 假件把它记进 `calls`，所以它必须留在签名里。
type ThreadStarter func(name string, arg string, run func()) ThreadHandle

// WinhostOps 对应 `deployfix.winhost` 里被壳用到的那三个名字。
type WinhostOps interface {
	// EnsureHiddenConsole 对应 `winhost.ensure_hidden_console()`。
	EnsureHiddenConsole()
	// ShowHiddenGUIWindow 对应 `winhost.show_hidden_gui_window(title=…)`。
	ShowHiddenGUIWindow(title string)
	// NativeWindows 对应 `winhost.native_windows()`（**取值原语，不进 calls**）。
	NativeWindows() bool
}

// BrowserOpener 对应 `webbrowser.open(url)`：返回"起没起来"。
type BrowserOpener func(url string) (bool, error)

// WindowOpenRequest 是一次"打开原生窗"的请求（`opener(url, title, ready=…, log_hint=…)`）。
type WindowOpenRequest struct {
	URL   string
	Title string
	// Ready 是"引擎就绪了吗"的探测回调（`lambda: engine_health_ok(base)`）；
	// 基址为空时参考实现传 None ⇒ 这里留 nil。
	Ready func() bool
	// LogHint 是失败页里那句日志提示（`open_ui` 那一条永远是空串 —— `ClientSession`
	// 没有 `log_path`；只有直接调 `_open_window` 的调用方才给得出值）。
	LogHint string
}

// WindowOpener 对应 `window_opener=`（nil → 本包的 `OpenWindow`）。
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

// ClockOps 对应 `time` 这一层被用到的两个名字。
//
// `Monotonic` 是**取值原语**（不进 calls）；`Sleep` 是动作（进 calls —— 等待窗口的
// 轮询次数是契约的一部分）。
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

// EngineStarter 对应 `deployfix.engine.start`（**壳不自己起进程**：那是 engine 那一层的原语，
// 它的闸门在那一层）。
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

// Deps 这一层的注入点（**逐个点名**，`Require()` 缺哪个 panic 哪个）。
//
// **没有写盘原语**（这一层不落盘）⇒ 没有写闸门；也没有"自己起进程"的原语
// ⇒ 子进程闸门只挂在"打开浏览器"那一处（§10.4 第 176 条：先数原语，再定闸门数）。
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
	OSName func() string
	// GateEnv 读闸门环境变量（nil → 当成"全关"）。
	GateEnv func(string) string
}

// InjectionPointCount 是这一层的注入点个数（装配守卫按它对账）。
func InjectionPointCount() int { return 15 }

// Require 逐个点名缺的注入点。
//
// 为什么逐项写死而不是反射：**值类型装箱进 `any` 之后不等于 nil**，反射守卫会退化成
// 永远绿的摆设（`internal/httpapi` 那条教训）。所以这里与 `assembly_test.go` 的那张表
// 是同一份清单，两边都要手工同步（少一行 = 那一个漏接时没人报）。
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

// ── 值语义助手（§10.4 第 158 条的硬检查项：形状逐档列全）──────────────────────
//
// 这一层的取值有**四条入径**（金标装载 / HTTP body / Go 结构体 / TOML），形状各不相同；
// 漏一档不是"少一个分支"，而是**整段静默不生效**。

// pyValue 复刻 `obj.get(key)`：`*pyjson.Object`（金标 / HTTP 那条路）与
// `map[string]any`（TOML / Go 结构体那条路）两种形状都认。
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

// isPythonDict 复刻 `isinstance(p, dict)`（金标与 HTTP 两条路给的形状不同）。
func isPythonDict(value any) bool {
	switch value.(type) {
	case map[string]any, *pyjson.Object:
		return true
	}
	return false
}

// pyList 复刻"可迭代的列表"：`[]any` / `[]map[string]any` / `[]string` 都认；
// 其余形状（含字符串）回空表 —— 参考实现那一层有 `isinstance(p, dict)` 兜底。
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

// pyStr 复刻 `str(value)` 的四个档：None → `None`、bool → `True`/`False`、
// 数字按字面量、字符串原样（**容器那一档不在本层契约里**，见 docs 有意差异）。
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

// pyTruthy 复刻 Python 的真值判定（**`json.Number("0")` 必须落进"假"那一档** ——
// 漏了它 `0` 会被当成"有个值"，§10.4 第 64/158 条）。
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

// pyRepr 复刻 Python 的 `repr(str)`（只覆盖本层会出现的那一档：单引号包裹 + 转义反斜杠与
// 单引号；非 ASCII 原样保留 —— Python 3 的 repr 就是这个行为）。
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
