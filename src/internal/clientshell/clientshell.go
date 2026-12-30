// Package clientshell 是 `client.py`（563 行，客户端壳）的 Go 实现（P4 第四块）。
//
// 壳**不含业务逻辑**（DECISIONS **D3**）：它只负责"把界面端起来 + 找到引擎 URL"——
// 拉起引擎（`internal/engine` 那一层）、打开界面、退出时收尾。换壳不碰引擎、不碰协议。
//
// # 降级链（本环境实测决定的；**三档**，每一档的判据与产物都是契约）
//
//	① 原生窗（Python 侧 = pywebview / Windows 上 WebView2）：装得上就走它；
//	② 系统浏览器（`webbrowser.open`）：原生窗不可用（缺依赖 / 建窗失败）就退这一档；
//	③ **只打印 URL**：浏览器也起不来就把它打出来（用户能自己点）——**永远**走到这里为止，
//	   绝不静默什么都不做。
//
// 三档的产物是 `ClientSession.Window`（`pywebview` / `browser` / `none`）与给用户看的那几句
// `Say` 文案 —— 金标 `cl_open_ui_*` 五条把三档的**判据与输出**逐字冻住。
//
// # 注入面（这一层真的会读机器 / 起进程 / 出网）
//
//	Threads      `threading.Thread(...).start()` / `.join(timeout)`
//	Webview      `import webview` + `create_window` + `start()`（**可选依赖**：装不上就是第 ② 档）
//	Winhost      `deployfix.winhost`（`ensure_hidden_console` / `show_hidden_gui_window` / `native_windows`）
//	Browser      `webbrowser.open(url)`
//	Foreground   `ctypes.WinDLL("user32")` + `ShowWindow` / `SetForegroundWindow`
//	Clock        `time.monotonic` / `time.sleep`
//	HTTPProbe    `urllib.request.urlopen`（探 `/api/v1/health`）
//	EngineStart  `deployfix.engine.start`（**壳不自己起进程** —— 那是 engine 那一层的原语）
//	EngineStop   `deployfix.engine.stop`
//	Capabilities `deployfix.capabilities.build_capabilities`
//	UpdateCheck  `deployfix.release.check_update`
//	Tray         `pystray`（可选依赖；装了才有托盘菜单）
//	ConfigLoader `deployfix.config.load_config`
//	OSName       `os.name`（`_force_foreground` 的 Windows 分支）
//	GateEnv      读闸门
//
// # 闸门（默认全关，挂在**生产原语**上）
//
//	出网（health 探活）  → `DEPLOYFIX_ENGINE_ALLOW_NETWORK`（**与 `internal/engine` 逐字节相同**：
//	                       探的就是引擎的 `/api/v1/health`，同一个原语不另开一道）
//	子进程（打开浏览器）  → `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（与全仓库那一串逐字节相同）
//
// **本层没有写盘原语** ⇒ **不新增写闸门**（造一个没有生产原语挂着的闸门常量就是一条假的
// "已防护"证据，§10.4 第 176 条）；诊断包落盘在 `deployfix.diagnostics` 那一层。
//
// 关着时**进门第一步**就如实回「未执行（闸门未开：`<ENV>`=1）」—— 绝不落进参考实现里
// "打开浏览器失败（…）"那个"试过了但失败"的形状。落痕哨兵 `ExternalCalls()` /
// `NetworkCalls()` 关着时恒 0。
package clientshell

import (
	"errors"
	"fmt"
	"strconv"
	"sync"

	"deployfix/src/internal/engine"
	"deployfix/src/internal/nativewindow"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tray"
)

// ── 用户可见常量（**逐字节照抄**参考实现；常量表也是契约）──────────────────────

// WindowTitle 主窗口标题（也是 `_SPLASH_HTML` 之外唯一被复用的展示串）。
const WindowTitle = "妙手（DeployFix）"

// TrayIconName 托盘图标名：**必须是纯 ASCII**。实测（v0.15.0）pystray 的 X11 后端把 icon 的
// title 按 latin-1 编码，中文标题会在 `pystray.Icon(...)` **构造时就抛 UnicodeEncodeError**
// （菜单项标签不受影响）。图标名只是给系统/无障碍用的标识，不面向用户，故用 ASCII。
const TrayIconName = "DeployFix"

// SplashHTML 是加载页正文（纯本地 HTML，不依赖引擎）——**全文是契约**。
const SplashHTML = `<!DOCTYPE html><html lang="zh"><head><meta charset="utf-8">
<style>
  html,body{margin:0;height:100%;background:#0f1115;color:#e8eaf0;
            font-family:"Segoe UI","Microsoft YaHei",system-ui,sans-serif;
            -webkit-user-select:none;user-select:none;overflow:hidden}
  .wrap{height:100%;display:flex;flex-direction:column;align-items:center;
        justify-content:center;gap:14px;animation:fade .35s ease}
  @keyframes fade{from{opacity:0;transform:translateY(6px)}to{opacity:1;transform:none}}
  .logo{font-size:30px;font-weight:600;letter-spacing:2px}
  .sub{font-size:13px;color:#9aa3b2}
  .dots{display:flex;gap:6px}
  .dots i{width:7px;height:7px;border-radius:50%;background:#4f7cff;opacity:.35;
          animation:p 1.1s infinite ease-in-out}
  .dots i:nth-child(2){animation-delay:.18s}.dots i:nth-child(3){animation-delay:.36s}
  @keyframes p{0%,100%{opacity:.25;transform:scale(.85)}50%{opacity:1;transform:scale(1.15)}}
  .hint{font-size:11.5px;color:#6b7385;max-width:420px;text-align:center;line-height:1.6}
  .fail{display:none;flex-direction:column;gap:8px;align-items:center}
  .fail b{color:#ffb4a2}
</style></head><body><div class="wrap">
  <div class="logo">妙手 DeployFix</div>
  <div class="sub" id="sub">正在启动…引擎就绪后自动进入界面</div>
  <div class="dots" id="dots"><i></i><i></i><i></i></div>
  <div class="hint" id="hint">首次启动要拉起本地引擎，通常几秒；无需重复双击。</div>
  <div class="fail" id="fail">
    <b>启动超时</b>
    <div class="hint" id="failHint"></div>
    <div class="hint">关掉本窗口重新双击即可；若反复失败，把上面的日志路径发给我们。</div>
  </div>
</div>
<script>
  window.__df_fail = function (msg) {
    document.getElementById("dots").style.display = "none";
    document.getElementById("sub").textContent = "没能启动成功";
    document.getElementById("hint").style.display = "none";
    document.getElementById("failHint").textContent = msg || "";
    document.getElementById("fail").style.display = "flex";
  };
</script></body></html>`

// 窗口尺寸（三处 `create_window` / `resize` 的口径；改一个就是改用户看到的窗口）。
const (
	// SplashWidth / SplashHeight `_open_window` 的加载窗（小窗）。
	SplashWidth, SplashHeight = 520, 320
	// SplashMinWidth / SplashMinHeight 加载窗的最小尺寸。
	SplashMinWidth, SplashMinHeight = 480, 300
	// MainWidth / MainHeight 主窗（也是窗口优先流程那一档的尺寸）。
	MainWidth, MainHeight = 1280, 860
	// MainMinWidth / MainMinHeight 主窗的最小尺寸。
	MainMinWidth, MainMinHeight = 900, 600
)

// 三档降级链的产物取值（`ClientSession.window`）。
const (
	// WindowNative 第 ① 档：原生窗。
	WindowNative = "pywebview"
	// WindowBrowser 第 ② 档：系统浏览器。
	WindowBrowser = "browser"
	// WindowNone 第 ③ 档：只打印 URL。
	WindowNone = "none"
)

// 就绪等待口径（`_open_window` / `_run_windowed` 的轮询窗口）。
const (
	// SplashTimeoutS 加载页等引擎就绪的默认窗口（秒）。
	SplashTimeoutS = 45.0
	// SplashMinShowS 加载页至少展示这么久（秒）—— 否则"秒开"会闪一下。
	SplashMinShowS = 0.9
	// SplashPollS / SplashIdleS 两条轮询间隔（等就绪 / 没给就绪回调时留的渲染时间）。
	SplashPollS = 0.25
	SplashIdleS = 1.2
	// WindowedTimeoutS 窗口优先流程等引擎的窗口（秒）。
	WindowedTimeoutS = 90.0
	// WindowedPollS 窗口优先流程的轮询间隔（秒）。
	WindowedPollS = 0.2
	// ReadyTimeoutS `engine_health_ok` 的默认超时（秒）。
	ReadyTimeoutS = 1.0
	// UpdateNoticeTimeoutS `update_notice(background=True)` 等后台线程的上限（秒）。
	UpdateNoticeTimeoutS = 5.0
	// ForegroundSleepS Windows 前台化那两次请求之间的停顿（秒）。
	ForegroundSleepS = 0.4
)

// ErrWindowClosed 由窗口层在"窗口没了"时回（`_open_window` 里那些 `suppress` 的位置）。
var ErrWindowClosed = errors.New("窗口已关闭")

// ── 会话事实 ────────────────────────────────────────────────────────────────

// Session 是"壳起来"的结果（`client.ClientSession`）。
type Session struct {
	BaseURL string
	Token   string
	// Window 实际用的后端：`pywebview` / `browser` / `none`。
	Window string
	Tray   bool
	Hints  []string
	// Update 有新版本时的结论（`release.UpdateInfo.to_dict()`）；没有就是 nil。
	Update any
}

// NewSession 建一个默认会话（`window` 缺省 `none`、`hints` 缺省空表）。
func NewSession(baseURL, token string) *Session {
	return &Session{BaseURL: baseURL, Token: token, Window: WindowNone, Hints: []string{}}
}

// ToDict 复刻 `ClientSession.to_dict()`（**键序照抄**：base_url / token / window / tray /
// hints / update）—— 它会原样进 CLI 的 `--json` 与验收日志。
func (s *Session) ToDict() *pyjson.Object {
	hints := make([]any, 0, len(s.Hints))
	for _, hint := range s.Hints {
		hints = append(hints, hint)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("base_url", s.BaseURL),
		pyjson.F("token", s.Token),
		pyjson.F("window", s.Window),
		pyjson.F("tray", s.Tray),
		pyjson.F("hints", hints),
		pyjson.F("update", s.Update),
	)
}

// UIURL 复刻 `ui_url(base_url, token="")`：界面地址（token 作为查询参数带上）。
func UIURL(baseURL string, token string) string {
	base := trimRightSlash(baseURL)
	if token != "" {
		return base + "/?token=" + token
	}
	return base + "/"
}

// EngineHealthOK 复刻 `engine_health_ok`：`GET /api/v1/health` 是否 200 且能解析出 JSON。
//
// 任何异常都当"未就绪"（探测本身绝不能把启动流程带崩）—— 所以这里**只回 bool**。
func (d Deps) EngineHealthOK(baseURL string, timeout float64) bool {
	url := trimRightSlash(baseURL) + "/api/v1/health"
	status, body, err := d.HTTPProbe(url, timeout)
	if err != nil {
		return false
	}
	if status != 200 {
		return false
	}
	if len(body) > 200 {
		body = body[:200] // 参考实现读的是 `resp.read(200)`
	}
	if len(body) == 0 {
		body = []byte("{}")
	}
	if _, err := pyjson.Decode(body); err != nil {
		return false
	}
	return true
}

// PreflightHints 复刻 `preflight_hints(caps)`：起壳前给用户看的提示（**只提示不阻塞**）。
//
// 取值形状**逐档列全**（`*pyjson.Object` / `map[string]any` / `[]any` / `json.Number` /
// `float64` / 整数 —— §10.4 第 158 条的硬检查项）：这一层从金标、HTTP body 与 Go 结构体
// 三条路都能拿到 caps，漏一档就是"整段静默不生效"。
func PreflightHints(caps any) []string {
	hints := []string{}
	if !pyTruthy(caps) {
		return []string{"未能读取能力表：可在界面里点「环境自检」查看"}
	}
	forms := pyValue(caps, "forms")
	if !pyTruthy(pyValue(forms, "local")) && !pyTruthy(pyValue(forms, "compose")) {
		hints = append(hints, "当前环境没有可用的部署形态：先运行 `deployfix setup` 看缺什么")
	}
	llm := pyValue(caps, "llm")
	online := 0
	for _, item := range pyList(pyValue(llm, "providers")) {
		if !isPythonDict(item) {
			continue
		}
		if pyStr(pyValue(item, "name")) != "ollama" && pyTruthy(pyValue(item, "configured")) {
			online++
		}
	}
	if online == 0 && !pyTruthy(pyValue(llm, "local_ollama")) {
		hints = append(hints, "还没配 LLM：运行 `deployfix setup` 填 API key（或让本机 Ollama 跑起来）")
	}
	if !pyTruthy(pyValue(pyValue(caps, "container"), "daemon")) {
		hints = append(hints, "未检测到容器后端：容器化项目暂时部署不了（`deployfix setup` 会给出安装命令）")
	}
	return hints
}

// ── 壳 ──────────────────────────────────────────────────────────────────────

// RunOptions 复刻 `ClientShell.run(...)` 的关键字参数。
type RunOptions struct {
	Window     bool
	Tray       bool
	Block      bool
	StopOnExit bool
	// StopEngineAfterWindow 是**关窗之后**再停引擎（v0.56.64，用户第 4 条）。
	//
	// 与 `StopOnExit` 的区别（两条都保留，各自可注入）：
	//   - `StopOnExit` 复刻参考实现的 `stop_on_exit`，挂在 `Shell.Run` 的 `defer` 上 ——
	//     窗口档**非阻塞返回** ⇒ 它在**用户关窗之前**就把引擎停了（金标 `cl_run_stop_on_exit`
	//     冻着这条形状，所以**不动它**）；
	//   - `StopEngineAfterWindow` 交给 `AwaitWindowClose`：关窗 →（画"正在关闭引擎…"）
	//     → 停引擎 → 等它真死 → 退出。生产装配走这一条。
	StopEngineAfterWindow bool
	// CloseAction 是**这一次跑**的关窗动作（v0.56.65 用户第 3 条）：`tray` / `exit`，空 ⇒ 默认 `tray`。
	//
	// 只是"初始值"：`ShellOptions.CloseActionReader` 非空时，**关窗那一刻**以它为准
	// （用户在设置页改完 `[client] close_action` 不必重启客户端）。
	CloseAction string
	URLOnly     bool
	CheckUpdate bool
	Title       string
	// OnEngineReady 引擎**就绪那一刻**的回调（第十九条轨道的加载页用它换页）。
	//
	// 为什么不是"等 `Run` 返回"：`Run` 的尾巴上还有能力表探测与更新检查（真起子进程 / 真出网），
	// 在装了 Docker 探测的机器上**实测要几十秒**（本轮真机：等于加载页白等 30s）。
	// 参考实现的 `_run_windowed` 也是"引擎 health 一 200 就换页"，不等后面那几件事。
	//
	// nil（默认）⇒ 一个字节都不多做：金标/单测的调用序列**逐条不变**（教训 261）。
	OnEngineReady func(session *Session)
}

// ShellOptions 复刻 `ClientShell.__init__` 里那几个"由调用方决定"的参数。
//
// **两个都是可选的，语义与参考实现逐字对应**：
//   - `WindowOpener` 为空 → `open_ui` 走本包的 `OpenWindow`（真 pywebview 路径），
//     并且 `run(window=True)` 会走**窗口优先流程**；
//   - 非空（测试 / 定制壳）→ 窗口由调用方自己管，我们只把 URL 交出去，也**不做**窗口优先流程。
type ShellOptions struct {
	// Config 对应 `config=`（nil 且 ConfigGiven=false → 走 `ConfigLoader`）。
	Config      map[string]any
	ConfigGiven bool
	// WindowOpener 对应 `window_opener=`（nil → 本包的真实现）。
	WindowOpener WindowOpener
	// NativeWindow 是**第 ⓪ 档：内嵌 WebView2 的原生窗口**（nil ⇒ 这一档不存在 ——
	// 老形状，调用序列与接线前**一字不差**，金标/单测不受影响）。
	//
	// 为什么它排在 `WindowOpener`（Edge 应用模式）前面：用户 2026-09-24 拍板换壳，
	// 要的是"任务栏 / 窗口图标 / 默认尺寸与位置全部归我们"——只有内嵌窗口做得到。
	// 一次真机 S1 已经把五条事实验过（窗口是我们进程的、类图标=exe 资源图标、
	// 尺寸按参数精确生效、居中生效、拿不到运行时回 nil）。
	//
	// 失败（非 Windows / 缺 WebView2 Runtime / 建窗失败）⇒ 本包**如实记一行**并落到
	// `WindowOpener` 那一档，绝不因此打不开界面（三档降级链的老口径）。
	NativeWindow NativeWindowOpener
	// Splash 起加载页宿主（第十九条轨道；nil = 不做加载页 —— 那是单测/定制壳的形状）。
	//
	// 非空 + 窗口档非空时，`Run(window=true)` 走"**先出加载页、引擎在后台起**"的流程
	// （对位参考实现的 `_run_windowed`，只是窗口后端换成了 Edge 应用模式/系统浏览器）。
	Splash SplashStarter
	// CloseActionReader 现读一次 `[client] close_action`（第二返回值 = 那个值认不认得）。
	//
	// 为什么是**函数**而不是一个字段：用户在设置页把动作改完之后，**不必重启客户端**
	// （关窗那一刻重读一次）。生产装配把它接到 `internal/cli` 已有的 `LoadConfig` 上；
	// nil ⇒ 用 `RunOptions.CloseAction`（默认 `tray`）。
	CloseActionReader func() (string, bool)
	// TrayIcon 起一个**通知区图标**（v0.56.65 用户第 3 条："关窗 = 收进托盘"）。
	//
	// 生产 = `tray.Start`（`internal/tray`，零新依赖、零 cgo）；nil ⇒ 这一档不存在 ⇒
	// 关窗动作退化成"彻底退出"（并**如实记一行**，不静默）。
	TrayIcon func(tray.Options) (*tray.Icon, error)
	// DiagExport 是托盘菜单那一项「导出诊断包」（v0.56.86 补齐；参考实现
	// `client._run_tray.on_diag` → `diagnostics.collect/write_bundle`）。
	//
	// 入参 = **这一份壳正在用的配置**（与 `Shell.Config()` 同一份：不再读第二次盘，
	// 免得菜单里那一份和人看的界面不是同一份）。返回 包路径 / 摘要 / 错误。
	//
	// nil ⇒ 这一项**如实说做不到**（说一句人话，不静默成功）——生产装配在
	// `internal/cli` 的 `systemClient` 里接上（复用 `deployfix diag` 那两个钩子）。
	//
	// 为什么在 `ShellOptions` 而不在 `Deps`：`Deps` 的注入点个数是跨包契约
	// （`acceptance/44` 逐项对账 `InjectionPointCount()`），`ShellOptions` 是按次
	// 交进来的"这一份壳用哪份配置"，加字段不影响那张账。
	DiagExport func(config map[string]any) (path string, summary string, err error)
	// TokenReader 现读一次"引擎此刻用的 token"（v0.56.136）。
	//
	// 只在托盘「打开界面」那一处用：读到的与这一页导航时用的**不一样** ⇒ 页面重新载入，
	// 因为引擎重启后旧 token 已经失效，留着一个全 401 的页面只会让用户以为"功能坏了"。
	// nil 或读不到（空串）⇒ 只把窗口叫回来（老形状，一字不差）。
	//
	// 为什么在 `ShellOptions` 而不在 `Deps`：同 `DiagExport` 的理由 —— `Deps` 的注入点
	// 个数是跨包契约（`acceptance/44` 逐项对账 `InjectionPointCount()`）。
	TokenReader func() string
	// Say 对应 `say=`（nil → 什么都不说）。
	Say func(string)
}

// NativeWindowOpener 是第 ⓪ 档的注入面：给一个窗口请求，**起一个内嵌原生窗口**。
//
// 返回即"窗口已经出来了"（消息循环在它自己的 OS 线程上跑，由调用方在退出前 `Wait()`）。
// 生产方式在 `internal/cli`（`nativewindow.Start` + 尺寸/图标/数据目录），
// 单测与验收给假件 —— 于是"这一档失败必须落回下一档"能在 **Linux CI** 上判。
type NativeWindowOpener func(request WindowOpenRequest) (nativewindow.Window, error)

// Shell 是壳：引擎管家 + 界面打开 + 可选托盘（全部外部动作可注入）。
type Shell struct {
	deps       Deps
	opts       ShellOptions
	config     map[string]any
	windowBoot bool
	// splashOff：这一次跑**不要**走加载页那条路（内部退回老路时置位，防自我递归）。
	splashOff bool
	// native：这一次用过的内嵌原生窗口（没有 ⇒ nil）。CLI 在进程退出前 `Wait()` 留住它 ——
	// 窗口属于**我们这条进程**，进程一退窗口就没了（与 Edge 档"窗口是浏览器进程的"相反）。
	native nativewindow.Window
	// v0.56.64（用户第 4 条）：关窗这件事的**跨阶段**状态 ——
	//
	//	closeRequested：用户点过 X（窗口一出来就装的那个**早期钩子**记的，见上的
	//	                `markCloseRequest`）——"加载页那几秒里关窗"正是靠它才不丢；
	//	splashHost：当前加载页宿主（`runSplashWindowed` 记的）——关窗时要**立刻**收掉它，
	//	            否则那一圈会白等到 splash 超时（实测：客户端与引擎在关窗后还活了一分多钟）。
	closeMu        sync.Mutex
	closeRequested bool
	splashHost     SplashHost
	// closeActionValue 是 `RunOptions.CloseAction` 记下来的初始值（`CloseActionReader` 优先）。
	closeActionValue string
	// uiMu / uiToken：界面上那一次导航用的令牌（v0.56.136）。
	//
	// 为什么要记：引擎**每次 start 都会重发 token**（`engine.go` 的头注：旧 token 立即失效），
	// 而界面地址里的 token 是**导航那一刻**写进去的 —— 引擎一重启（换版、托盘退出再打开、
	// 崩溃后被拉起），已经开着的那一页就全是 401。实测（v0.56.135 真机）：设置页整页
	// 显示「读取失败：缺少或错误的 X-DeployFix-Token」、点保存只回「没有改动」，
	// 用户原话就是「全都保存不上」；而托盘「打开界面」只 Show 窗口、不会重新导航，
	// 于是**没有出口**，只能退出客户端重开。
	//
	// 记它做什么：托盘叫回窗口时比对"盘上现在的 token"和"这一页用的 token"，不一样就
	// 重新导航一次 —— 出口就有了，而且只在真的换了令牌时才重载（不打断正在编辑的页面）。
	uiMu    sync.Mutex
	uiToken string
}

// NewShell 建壳（`config` 缺省时走 `ConfigLoader`，失败回落空表 —— 对应参考实现
// `_load_config` 的 `except ConfigError: return {}`）。
func NewShell(deps Deps, opts ShellOptions) *Shell {
	deps.Require()
	config := opts.Config
	if !opts.ConfigGiven {
		loaded, err := deps.ConfigLoader()
		if err != nil {
			loaded = nil
		}
		config = loaded
	}
	if config == nil {
		config = map[string]any{}
	}
	return &Shell{deps: deps, opts: opts, config: config}
}

// Config 是壳拿到的配置（CLI / 验收读它）。
func (s *Shell) Config() map[string]any { return s.config }

func (s *Shell) say(message string) {
	if s.opts.Say != nil {
		s.opts.Say(message)
	}
}

// StartEngine 复刻 `start_engine`（复用 P0 的 `engine.start`；幂等）。
func (s *Shell) StartEngine() (EngineInfo, error) { return s.deps.EngineStart(s.config) }

// StopEngine 复刻 `stop_engine`。
func (s *Shell) StopEngine() (bool, error) { return s.deps.EngineStop(s.config) }

// Capabilities 复刻 `capabilities`（失败**不阻塞**起壳：参考实现用 `suppress` 包着）。
func (s *Shell) Capabilities() (map[string]any, error) {
	caps, err := s.deps.Capabilities(s.config)
	if err != nil {
		return nil, err
	}
	return caps, nil
}

// CheckUpdate 复刻 `check_update`：返回 `UpdateInfo.to_dict()` 或 nil。
func (s *Shell) CheckUpdate() (any, error) {
	info, err := s.deps.UpdateCheck(s.config)
	if err != nil {
		return nil, err
	}
	if provider, ok := info.(interface{ ToDict() *pyjson.Object }); ok {
		return provider.ToDict(), nil
	}
	return info, nil
}

func (s *Shell) safeCheck() any {
	update, err := s.CheckUpdate()
	if err != nil {
		return nil
	}
	return update
}

// UpdateNotice 复刻 `update_notice(background=True, timeout=5.0)`。
//
// `background=True`（默认，真启动路径）：**起后台线程查** —— 双击打开不该为了一次网络请求
// 多等几秒；查不到就算了，下次启动再说。`background=False` 用于 CLI / 测试（同步）。
func (s *Shell) UpdateNotice(background bool, timeout float64) any {
	if !background {
		return s.safeCheck()
	}
	holder := struct{ update any }{}
	thread := s.deps.Threads("deployfix-update-check", "", func() {
		holder.update = s.safeCheck()
	})
	thread.Join(timeout)
	return holder.update
}

// OpenUI 复刻 `open_ui`：**三档降级链**（原生窗 → 系统浏览器 → 只打印 URL）。
//
// 返回实际用的后端名（同时写进 `session.Window`）。
func (s *Shell) OpenUI(session *Session, title string) string {
	url := UIURL(session.BaseURL, session.Token)
	backend, err := s.openWindow(session, title, url)
	if err == nil && backend != "" {
		session.Window = backend
		return backend
	}
	if err != nil {
		s.say("原生窗口不可用（" + err.Error() + "），改用系统浏览器")
	}
	if ok, browserErr := s.deps.Browser(url); browserErr == nil && ok {
		session.Window = WindowBrowser
		return WindowBrowser
	} else if browserErr != nil {
		s.say("打开浏览器失败（" + browserErr.Error() + "）")
	}
	session.Window = WindowNone
	s.say("请手动打开：" + url)
	return WindowNone
}

// openWindow 走窗口档的降级：⓪ 内嵌原生窗口 → ① 注入的 `WindowOpener` 或本包真实现。
func (s *Shell) openWindow(session *Session, title string, url string) (string, error) {
	request := WindowOpenRequest{URL: url, Title: title, Ready: s.readyFunc(session.BaseURL)}
	backend, err := s.openWindowRequest(request)
	if err == nil && backend != "" {
		// 记下"这一页用的是哪个 token"（托盘叫回窗口时要比对，见 Shell.uiToken）。
		s.rememberUIToken(session.Token)
	}
	return backend, err
}

// rememberUIToken 记下这一页导航时用的令牌。
func (s *Shell) rememberUIToken(token string) {
	s.uiMu.Lock()
	s.uiToken = token
	s.uiMu.Unlock()
}

// uiTokenStale 判断"盘上现在的 token"是否已经和这一页用的不一样。
//
// 读不到（nil / 空串）⇒ false：不知道就别动用户的页面（宁可只 Show）。
func (s *Shell) uiTokenStale() (string, bool) {
	if s.opts.TokenReader == nil {
		return "", false
	}
	fresh := s.opts.TokenReader()
	if fresh == "" {
		return "", false
	}
	s.uiMu.Lock()
	used := s.uiToken
	s.uiMu.Unlock()
	if used == "" || used == fresh {
		return "", false
	}
	return fresh, true
}

// openWindowRequest 是**窗口档自己的降级链**（每一处开窗都必须经过它）：
//
//	⓪ `NativeWindow`（内嵌 WebView2 原生窗口）—— 用户 2026-09-24 拍板的那一档；
//	① `WindowOpener`（Edge 应用模式 / 定制壳）或本包真实现。
//
// 为什么把 ⓪ 放在这里而不是 `deps.OpenWindow` 里：这一档**要我们自己持有窗口**
// （进程退出前 `Wait()`），属于壳的编排责任；而 `deps.OpenWindow` 是"把 URL 交给宿主"
// 那条老契约（PyInstaller/pywebview 时代的对位）。
func (s *Shell) openWindowRequest(request WindowOpenRequest) (string, error) {
	if s.opts.NativeWindow != nil {
		window, err := s.opts.NativeWindow(request)
		if err == nil && window != nil {
			s.native = window
			window.Navigate(request.URL)
			// ★ v0.56.64（用户第 4 条）：**窗口一出来就装关窗钩子**（只记一笔 + 收掉加载页宿主）。
			// 为什么这么早：窗口从"出来"到"引擎就绪"之间还隔着加载页那几秒，用户完全可能
			// 在那时就点 X —— 那时 `AwaitWindowClose` 还没轮到，没有这个早期钩子的话
			// 那一笔就丢了（实测：客户端与引擎在关窗后还活了一分多钟才收）。
			if window.OnClose(func() bool {
				// ★ v0.56.65（用户第 3 条）：「关窗 = 收进托盘」那一档在这里就分流 ——
				// 窗口藏起来、**不**记"用户要退出"那一笔、也**不**收加载页宿主
				// （引擎该继续起，用户随时能从托盘里把界面叫回来）。
				if action, known := s.closeActionOf(""); action == CloseActionTray && s.opts.TrayIcon != nil {
					if !known {
						s.say("配置里的关窗动作认不出（`[client] close_action`）：按默认「收进托盘」办")
					}
					window.Hide()
					s.say("已收进托盘：窗口藏起来了，引擎继续在后台跑（托盘图标里可以「打开界面」「导出诊断包」或「退出妙手」）")
					return false // 拦下这次关窗：窗口留着（只是藏起来了），托盘负责叫回来
				}
				if s.markCloseRequest() {
					s.say("你点了关窗：正在收尾（这一档的关闭动画由窗口那段负责）")
				}
				s.abortSplash() // 让加载页那一圈的 `host.Wait` 立刻返回，别白等超时
				return false    // 拦下：真正的收尾在 `AwaitWindowClose` 里做
			}) {
				s.say("已装上关窗钩子（关窗会被拦下，先做收尾再退出）")
			}
			// **词表纪律**：`Session.Window` 只认参考实现那三个词（`pywebview` / `browser` /
			// `none`，冻结在 `Constants()` 与金标域里）⇒ 这一档与 Edge 档一样回
			// `WindowNative`（语义 = "有一个独立窗口宿主"），真实后端（`webview2`）只在日志里说。
			hwnd := ""
			if window.HWND() != 0 {
				hwnd = "，hwnd=0x" + strconv.FormatUint(uint64(window.HWND()), 16)
			}
			s.say("内嵌窗口已打开（后端 " + window.Backend() + hwnd + "）：" + request.URL)
			return WindowNative, nil
		}
		// 失败 ⇒ **如实记一行**再落回下一档（缺运行时与"平台没有"要说清是哪种）。
		s.say(nativewindow.Describe(err) + "，改用下一档窗口宿主")
	}
	if s.opts.WindowOpener != nil {
		return s.opts.WindowOpener(request)
	}
	return s.deps.OpenWindow(request, SplashTimeoutS, SplashMinShowS)
}

// NativeWindow 返回这一次用过的内嵌原生窗口（没有 ⇒ nil）。
//
// 调用方（`internal/cli` 的客户端档）在进程退出前必须 `Wait()`：窗口跑在它自己的
// OS 线程上，主协程一退进程就结束、窗口跟着没了（Edge 档不存在这件事 —— 那时窗口是浏览器进程的）。
func (s *Shell) NativeWindow() nativewindow.Window { return s.native }

// readyFunc 复刻 `ready=(lambda: engine_health_ok(base)) if base else None`。
func (s *Shell) readyFunc(baseURL string) func() bool {
	if baseURL == "" {
		return nil
	}
	return func() bool { return s.deps.EngineHealthOK(baseURL, ReadyTimeoutS) }
}

// RunTray 复刻 `run_tray`（装了 pystray 才有；失败只提示，不崩）。
func (s *Shell) RunTray(session *Session, block bool) bool {
	ok, err := s.deps.Tray(session, s, block)
	if err != nil {
		s.say("托盘不可用（" + err.Error() + "）：" + session.BaseURL)
		return false
	}
	return ok
}

// Run 复刻 `ClientShell.run(...)`：起引擎 →（可选）托盘 / 窗口 → 返回会话事实。
//
// `URLOnly=true`：只确保引擎在跑并返回 URL（脚本 / 无人值守 / CI 用，不开 GUI）。
// `CheckUpdate=true`：顺带查一次更新（**后台、不阻塞**；结论进 `session.Update`）。
func (s *Shell) Run(opts RunOptions) (*Session, error) {
	// 关窗动作的**初始值**（v0.56.65）；关窗那一刻若 `CloseActionReader` 在，以它为准。
	s.closeActionValue = opts.CloseAction
	if opts.Window && !opts.URLOnly && !opts.Tray && !s.windowBoot {
		// 窗口优先流程：Python 那条（`WindowOpener == nil` ⇒ 本包真 pywebview）走 `runWindowed`；
		// Go 生产（窗口后端 = Edge 应用模式/系统浏览器，`WindowOpener != nil`）走**加载页**那条
		// —— 两者形状同一个意图："先让用户看见东西，引擎在后台起"。
		if s.opts.WindowOpener == nil {
			return s.runWindowed(opts)
		}
		if s.opts.Splash != nil && !s.splashOff {
			return s.runSplashWindowed(opts)
		}
	}
	// 窗口版产物（PyInstaller `console=False`）**自己没有控制台**：先分一个**隐藏**控制台，
	// 后面所有探测子进程就继承它 —— 否则每个都弹一个终端窗口。
	s.deps.Winhost.EnsureHiddenConsole()
	info, err := s.StartEngine()
	if err != nil {
		return nil, err
	}
	session := NewSession(info.BaseURL(), info.Token())
	s.say("引擎已就绪：" + session.BaseURL)
	// 引擎就绪那一刻的回调（加载页靠它换页 —— **不等**后面的能力表/更新检查）。
	if opts.OnEngineReady != nil {
		opts.OnEngineReady(session)
	}
	if caps, capsErr := s.Capabilities(); capsErr == nil {
		session.Hints = PreflightHints(caps)
	}
	for _, hint := range session.Hints {
		s.say("提示：" + hint)
	}
	defer func() {
		if opts.StopOnExit {
			_, _ = s.StopEngine()
		}
	}()
	if opts.CheckUpdate {
		session.Update = s.UpdateNotice(!opts.URLOnly, UpdateNoticeTimeoutS)
		if session.Update != nil {
			s.say("提示：有新版本 " + pyStr(pyValue(session.Update, "available")) +
				"（当前 " + pyStr(pyValue(session.Update, "current")) + "）：" +
				pyStr(pyValue(session.Update, "url")))
		}
	}
	if opts.URLOnly {
		return session, nil
	}
	if opts.Tray {
		session.Tray = s.RunTray(session, opts.Block && !opts.Window)
	}
	if opts.Window {
		s.OpenUI(session, opts.Title)
	} else if !opts.Tray {
		s.say("界面地址：" + UIURL(session.BaseURL, session.Token))
	}
	return session, nil
}

// runWindowed 复刻 `_run_windowed`（v0.56.4 的"先出窗口、引擎在后台起"流程）。
//
// 缺 pywebview / 建窗失败 → **回退** `run(window=False)` 的老路径（不因新流程打不开）。
func (s *Shell) runWindowed(opts RunOptions) (*Session, error) {
	if !s.deps.Webview.Available() {
		return s.Run(RunOptions{Window: false, Tray: false, StopOnExit: opts.StopOnExit,
			CheckUpdate: opts.CheckUpdate, Title: opts.Title})
	}
	holder := struct {
		session *Session
		errText string
	}{}
	boot := func() {
		s.windowBoot = true // 防重入（内部那次 run 不再开窗）
		defer func() { s.windowBoot = false }()
		session, err := s.Run(RunOptions{Window: false, Tray: false, StopOnExit: false,
			CheckUpdate: opts.CheckUpdate, Title: opts.Title})
		if err != nil {
			holder.errText = err.Error()
			return
		}
		holder.session = session
	}
	s.deps.Threads("client-start-engine", "", boot)
	window, err := s.deps.Webview.CreateWindow(opts.Title, MainWidth, MainHeight,
		MainMinWidth, MainMinHeight)
	if err != nil {
		return s.Run(RunOptions{Window: false, Tray: false, StopOnExit: opts.StopOnExit,
			CheckUpdate: opts.CheckUpdate, Title: opts.Title})
	}
	swap := func() {
		deadline := s.deps.Clock.Monotonic() + WindowedTimeoutS
		for s.deps.Clock.Monotonic() < deadline {
			if holder.errText != "" || holder.session != nil {
				break
			}
			s.deps.Clock.Sleep(WindowedPollS)
		}
		session := holder.session
		if session == nil {
			message := holder.errText
			if message == "" {
				message = "引擎启动超时（90s）"
			}
			window.EvaluateJS("window.__df_fail(" + pyRepr("原因："+message) + ")")
			return
		}
		window.LoadURL(UIURL(session.BaseURL, session.Token))
		window.Resize(MainWidth, MainHeight)
		s.deps.ForceForeground(window)
	}
	s.deps.Threads("deployfix-window-swap", "", swap)
	func() {
		defer func() {
			if opts.StopOnExit {
				_, _ = s.StopEngine()
			}
		}()
		s.deps.Webview.Start()
	}()
	if holder.session != nil {
		return holder.session, nil
	}
	// 参考实现这里是 `holder["session"] or ClientSession()`，而 `ClientSession` 的
	// `base_url` / `token` 是**必填**字段 ⇒ 这条路上它抛 `TypeError`（"启动失败"那条路
	// 并不能回一个空会话）。Go 如实回错：**不回**一个"看着成功"的空会话。
	return nil, fmt.Errorf("引擎没能起来（%s），参考实现在这条路上抛 TypeError"+
		"（ClientSession 缺必填参数）：Go 如实报错", holder.errText)
}

// runSplashWindowed 是 Go 生产窗口档的"窗口优先流程"：**先把加载页开出来，引擎在后台起**。
//
// 形状与 `runWindowed`（pywebview 那条）逐条对位，只有两处不同：
//
//	① 加载页不是"窗口自己渲染的 HTML"，而是本层临时起的本机服务（见 `splash.go` 的
//	   "为什么不是本地 HTML 文件"）；换页也不是 `window.LoadURL`，而是页面自己按
//	   `/state` → `/go`（302）跳过去 —— Edge 应用模式与系统浏览器都给不了我们窗口句柄；
//	② 窗口那一档**开不出来**时（没有 Edge、浏览器也起不来）退回老路：老路自己会走第 ②/③ 档
//	   并把地址打出来（`OpenUI`），而不是在这里静默丢掉"界面没开"这件事。
//
// 闸门：加载页宿主自带（`DEPLOYFIX_ENGINE_ALLOW_NETWORK`，见 `splash.go`）；起引擎那一路的
// 闸门与老路**同一份**（`EngineStart` 自己的 requireGates）。
func (s *Shell) runSplashWindowed(opts RunOptions) (*Session, error) {
	legacy := func(reason string) (*Session, error) {
		s.say(reason + "：直接起引擎，就绪后再打开界面")
		// 退回**老路**（先起引擎、就绪了再开窗）：这条路上窗口仍旧按三档降级链去开
		// （没有宿主就把地址打出来），只是不再有加载页。`splashOff` 防自我递归。
		s.splashOff = true
		defer func() { s.splashOff = false }()
		return s.Run(RunOptions{Window: opts.Window, Tray: opts.Tray, Block: opts.Block,
			StopOnExit: opts.StopOnExit, CheckUpdate: opts.CheckUpdate, Title: opts.Title})
	}
	host, err := s.opts.Splash(opts.Title)
	if err != nil {
		return legacy("加载页起不来（" + err.Error() + "）")
	}
	started := s.deps.Clock.Monotonic()
	// **必须走 `openWindowRequest`**（不是直接 `s.opts.WindowOpener`）：加载页这一条路上
	// 也要先试第 ⓪ 档（内嵌原生窗口）—— 否则用户装的那一档只在"引擎已经就绪"时才生效，
	// 而真正常见的启动路径恰恰是这一条（先出加载页、引擎在后台起）。
	backend, openErr := s.openWindowRequest(WindowOpenRequest{
		URL: host.URL(), Title: opts.Title,
		// 加载页失败时页面显示的那句"日志在哪"（与 `swapWindow` 的缺省口径同一句）。
		LogHint: "请查看应用数据目录下的日志",
	})
	if openErr != nil || backend == "" {
		host.Close()
		if openErr != nil {
			return legacy("窗口开不出来（" + openErr.Error() + "）")
		}
		return legacy("这一档没有可用的窗口宿主")
	}
	// 如实说：加载页地址**不带令牌**（就绪之后由 `/go` 的 302 把带令牌的界面地址交给浏览器），
	// 所以这一行可以直接打出来给用户/排查者看（"窗口到底开在哪"是常见的排查点）。
	s.say("加载页已打开（" + backend + "）：" + host.URL() +
		"　引擎在后台启动，就绪后页面自动进入界面")
	// 关窗时要能**立刻**把这一圈的 `host.Wait` 叫醒（见 `abortSplash`）。
	s.noteSplashHost(host)
	defer func() { s.noteSplashHost(nil) }()

	holder := struct {
		session *Session
		errText string
	}{}
	// 引擎**就绪那一刻**记下来（不等 `Run` 的尾巴：能力表探测 + 更新检查在真机上要几十秒）。
	// 用带缓冲的 channel 当"一次性事件"（回调可能在主协程开始等之前就发生）。
	ready := make(chan *Session, 1)
	boot := func() {
		s.windowBoot = true // 防重入（内部那次 run 不再开窗）
		defer func() { s.windowBoot = false }()
		session, err := s.Run(RunOptions{Window: false, Tray: false, StopOnExit: false,
			CheckUpdate: opts.CheckUpdate, Title: opts.Title,
			OnEngineReady: func(session *Session) {
				select {
				case ready <- session:
				default:
				}
			}})
		if err != nil {
			holder.errText = err.Error()
			return
		}
		holder.session = session
	}
	s.deps.Threads("client-start-engine", "", boot)

	defer func() {
		if opts.StopOnExit {
			_, _ = s.StopEngine()
		}
	}()
	deadline := s.deps.Clock.Monotonic() + WindowedTimeoutS
	var session *Session
	for s.deps.Clock.Monotonic() < deadline {
		select {
		case session = <-ready:
		default:
		}
		if session != nil || holder.errText != "" {
			break
		}
		s.deps.Clock.Sleep(WindowedPollS)
	}
	if session == nil && holder.errText == "" {
		// 循环里最后一次读（`select` 的 default 可能刚好错过上一次写）。
		select {
		case session = <-ready:
		default:
		}
	}
	if session == nil {
		message := holder.errText
		if message == "" {
			message = "引擎启动超时（90s）"
		}
		host.FailedAtPort("原因："+message, engine.PendingPort(s.config))
		host.Wait(3.0) // 让页面把那一块画出来
		host.Close()
		// 与 `runWindowed` 同一条口径：**不回**一个"看着成功"的空会话。
		return nil, fmt.Errorf("引擎没能起来（%s），参考实现在这条路上抛 TypeError"+
			"（ClientSession 缺必填参数）：Go 如实报错", holder.errText)
	}
	// 加载页**至少展示** `SplashMinShowS`（否则"秒开"会闪一下）。
	if remain := SplashMinShowS - (s.deps.Clock.Monotonic() - started); remain > 0 {
		s.deps.Clock.Sleep(remain)
	}
	appURL := UIURL(session.BaseURL, session.Token)
	host.Ready(appURL)
	if !host.Wait(SplashTimeoutS) {
		// 页面没来跳（窗口被用户关了 / 浏览器没渲染）——**如实说一句**，并且**别留一个死页面**：
		// 先把失败原因写进 `/state`（页面会把它画到"启动超时"那一块），给页面一点时间收尾，
		// 再拆服务。直接 `Close` 会让页面停在一个永远轮询不到东西的加载页上。
		s.say("加载页没有被跳转（窗口关掉了？）：界面地址 " + appURL)
		host.Failed("界面已经就绪，但加载页没能自动跳转：请手动打开 " + appURL)
		host.Wait(3.0)
	}
	host.Close()
	// 窗口档如实记进会话事实（`Session.Window` 的词表：pywebview / browser / none）——
	// 不写的话 CLI 会打「窗口后端：none」，而窗口其实开着（排查时最误导人的那种）。
	session.Window = backend
	return session, nil
}

// OpenWindow 复刻 `_open_window`：用 pywebview 开原生窗口（**第 ① 档的真实现**）。
//
// 没装 / 开不了 → 回空串降级（`open_ui` 会接着走第 ② 档）；`CreateWindow` 抛错 → 回 error
// （参考实现里那个异常会冒到 `open_ui` 的 except，措辞是"原生窗口不可用（…）"）。
func (d Deps) OpenWindow(request WindowOpenRequest, timeoutS float64, minShowS float64) (string, error) {
	if !d.Webview.Available() {
		return "", nil
	}
	d.ensureWindowShown(request.Title)
	window, err := d.Webview.CreateWindow(request.Title, SplashWidth, SplashHeight,
		SplashMinWidth, SplashMinHeight)
	if err != nil {
		return "", err
	}
	if window == nil {
		return "", nil // 参考实现：`return "pywebview" if window is not None else ""`
	}
	d.swapWindow(window, request, timeoutS, minShowS)
	d.Webview.Start() // 阻塞到窗口关闭（生产）
	return WindowNative, nil
}

// swapWindow 复刻 `_open_window` 里那个 `_swap()`：后台等就绪 → 换页进界面（并放大到主窗口
// 尺寸）；超时 → 加载层变成失败说明。
func (d Deps) swapWindow(window Window, request WindowOpenRequest, timeoutS float64,
	minShowS float64) {
	swap := func() {
		started := d.Clock.Monotonic()
		deadline := started + max(timeoutS, 5.0)
		isReady := false
		for d.Clock.Monotonic() < deadline {
			if request.Ready == nil {
				d.Clock.Sleep(SplashIdleS) // 没给就绪回调：留一点渲染时间
				isReady = true
				break
			}
			isReady = request.Ready()
			if isReady {
				break
			}
			d.Clock.Sleep(SplashPollS)
		}
		if isReady {
			d.ForceForeground(window)
			remain := minShowS - (d.Clock.Monotonic() - started)
			if remain > 0 {
				d.Clock.Sleep(remain)
			}
			window.LoadURL(request.URL)
			window.Resize(MainWidth, MainHeight)
			return
		}
		hint := request.LogHint
		if hint == "" {
			hint = "请查看应用数据目录下的日志"
		}
		window.EvaluateJS("window.__df_fail(" + pyRepr("日志："+hint) + ")")
	}
	d.Threads("deployfix-splash-swap", "", swap)
}

// ensureWindowShown 复刻 `_ensure_window_shown`：把**被启动方藏起来**的自家窗口显示出来
// （Windows 专属；非原生 Windows 上不启线程）。
func (d Deps) ensureWindowShown(title string) {
	if !d.Winhost.NativeWindows() {
		return
	}
	d.Threads("deployfix-window-visible", title, func() {
		d.Winhost.ShowHiddenGUIWindow(title)
	})
}

// ForceForeground 复刻 `_force_foreground`：把窗口弄到前台（Windows 上用 SetForegroundWindow；
// 其它平台退化为前端 JS 聚焦）。
//
// 为什么不是"创建时 on_top 就完事"：那会让窗口**永远置顶**（遮挡别的程序）。这里只在切换页面
// 这一瞬间置顶 + 请求前台，随后立刻取消置顶。
func (d Deps) ForceForeground(window Window) {
	window.OnTop(true) // 短暂置顶，确保不被压在后台
	window.Show()      // 已显示也算幂等
	window.Restore()   // 若被最小化 → 还原
	if d.OSName() == "nt" {
		d.Foreground.AcquireDLL("user32")
		hwnd := window.HWND()
		if hwnd != 0 {
			d.Foreground.ShowWindow(hwnd, 5)       // SW_SHOW
			d.Foreground.SetForegroundWindow(hwnd) // 请求前台焦点
		}
		d.Clock.Sleep(ForegroundSleepS)
		if hwnd != 0 {
			d.Foreground.SetForegroundWindow(hwnd) // 再请求一次（Windows 有时会忽略首次）
		}
	}
	window.OnTop(false) // 取消置顶（不要一直挡着别人）
	window.EvaluateJS("try{window.focus()}catch(e){}")
}

// Constants 把常量表交给金标对账（`constants` 那一段）——**缺一项就是一个漂移入口**。
func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("WINDOW_TITLE", WindowTitle),
		pyjson.F("TRAY_ICON_NAME", TrayIconName),
		pyjson.F("SPLASH_HTML", SplashHTML),
		pyjson.F("WINDOW_NATIVE", WindowNative),
		pyjson.F("WINDOW_BROWSER", WindowBrowser),
		pyjson.F("WINDOW_NONE", WindowNone),
		pyjson.F("SPLASH_WIDTH", SplashWidth),
		pyjson.F("SPLASH_HEIGHT", SplashHeight),
		pyjson.F("MAIN_WIDTH", MainWidth),
		pyjson.F("MAIN_HEIGHT", MainHeight),
		pyjson.F("SPLASH_TIMEOUT_S", SplashTimeoutS),
		pyjson.F("SPLASH_MIN_SHOW_S", SplashMinShowS),
		pyjson.F("WINDOWED_TIMEOUT_S", WindowedTimeoutS),
	)
}

func trimRightSlash(text string) string {
	end := len(text)
	for end > 0 && text[end-1] == '/' {
		end--
	}
	return text[:end]
}
