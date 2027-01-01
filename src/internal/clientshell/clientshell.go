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

// WindowTitle 主窗口标题（也是 `_SPLASH_HTML` 之外唯一被复用的展示串）。
const WindowTitle = "妙手（DeployFix）"

const TrayIconName = "DeployFix"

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
	WindowNative  = "pywebview"
	WindowBrowser = "browser"
	WindowNone    = "none"
)

const (
	// SplashTimeoutS 加载页等引擎就绪的默认窗口（秒）。
	SplashTimeoutS = 45.0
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

func UIURL(baseURL string, token string) string {
	base := trimRightSlash(baseURL)
	if token != "" {
		return base + "/?token=" + token
	}
	return base + "/"
}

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
		body = body[:200]
	}
	if len(body) == 0 {
		body = []byte("{}")
	}
	if _, err := pyjson.Decode(body); err != nil {
		return false
	}
	return true
}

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

type RunOptions struct {
	Window                bool
	Tray                  bool
	Block                 bool
	StopOnExit            bool
	StopEngineAfterWindow bool
	CloseAction           string
	URLOnly               bool
	CheckUpdate           bool
	Title                 string
	OnEngineReady         func(session *Session)
}

type ShellOptions struct {
	Config            map[string]any
	ConfigGiven       bool
	WindowOpener      WindowOpener
	NativeWindow      NativeWindowOpener
	Splash            SplashStarter
	CloseActionReader func() (string, bool)
	TrayIcon          func(tray.Options) (*tray.Icon, error)
	DiagExport        func(config map[string]any) (path string, summary string, err error)
	TokenReader       func() string
	Say               func(string)
}

type NativeWindowOpener func(request WindowOpenRequest) (nativewindow.Window, error)

// Shell 是壳：引擎管家 + 界面打开 + 可选托盘（全部外部动作可注入）。
type Shell struct {
	deps           Deps
	opts           ShellOptions
	config         map[string]any
	windowBoot     bool
	splashOff      bool
	native         nativewindow.Window
	closeMu        sync.Mutex
	closeRequested bool
	splashHost     SplashHost
	// closeActionValue 是 `RunOptions.CloseAction` 记下来的初始值（`CloseActionReader` 优先）。
	closeActionValue string
	uiMu             sync.Mutex
	uiToken          string
}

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

func (s *Shell) Config() map[string]any { return s.config }

func (s *Shell) say(message string) {
	if s.opts.Say != nil {
		s.opts.Say(message)
	}
}

func (s *Shell) StartEngine() (EngineInfo, error) { return s.deps.EngineStart(s.config) }

func (s *Shell) StopEngine() (bool, error) { return s.deps.EngineStop(s.config) }

func (s *Shell) Capabilities() (map[string]any, error) {
	caps, err := s.deps.Capabilities(s.config)
	if err != nil {
		return nil, err
	}
	return caps, nil
}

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

func (s *Shell) openWindowRequest(request WindowOpenRequest) (string, error) {
	if s.opts.NativeWindow != nil {
		window, err := s.opts.NativeWindow(request)
		if err == nil && window != nil {
			s.native = window
			window.Navigate(request.URL)
			if window.OnClose(func() bool {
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
			hwnd := ""
			if window.HWND() != 0 {
				hwnd = "，hwnd=0x" + strconv.FormatUint(uint64(window.HWND()), 16)
			}
			s.say("内嵌窗口已打开（后端 " + window.Backend() + hwnd + "）：" + request.URL)
			return WindowNative, nil
		}
		s.say(nativewindow.Describe(err) + "，改用下一档窗口宿主")
	}
	if s.opts.WindowOpener != nil {
		return s.opts.WindowOpener(request)
	}
	return s.deps.OpenWindow(request, SplashTimeoutS, SplashMinShowS)
}

func (s *Shell) NativeWindow() nativewindow.Window { return s.native }

func (s *Shell) readyFunc(baseURL string) func() bool {
	if baseURL == "" {
		return nil
	}
	return func() bool { return s.deps.EngineHealthOK(baseURL, ReadyTimeoutS) }
}

func (s *Shell) RunTray(session *Session, block bool) bool {
	ok, err := s.deps.Tray(session, s, block)
	if err != nil {
		s.say("托盘不可用（" + err.Error() + "）：" + session.BaseURL)
		return false
	}
	return ok
}

func (s *Shell) Run(opts RunOptions) (*Session, error) {
	s.closeActionValue = opts.CloseAction
	if opts.Window && !opts.URLOnly && !opts.Tray && !s.windowBoot {
		if s.opts.WindowOpener == nil {
			return s.runWindowed(opts)
		}
		if s.opts.Splash != nil && !s.splashOff {
			return s.runSplashWindowed(opts)
		}
	}
	s.deps.Winhost.EnsureHiddenConsole()
	info, err := s.StartEngine()
	if err != nil {
		return nil, err
	}
	session := NewSession(info.BaseURL(), info.Token())
	s.say("引擎已就绪：" + session.BaseURL)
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
	return nil, fmt.Errorf("引擎没能起来（%s），参考实现在这条路上抛 TypeError"+
		"（ClientSession 缺必填参数）：Go 如实报错", holder.errText)
}

func (s *Shell) runSplashWindowed(opts RunOptions) (*Session, error) {
	legacy := func(reason string) (*Session, error) {
		s.say(reason + "：直接起引擎，就绪后再打开界面")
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
	backend, openErr := s.openWindowRequest(WindowOpenRequest{
		URL: host.URL(), Title: opts.Title,
		LogHint: "请查看应用数据目录下的日志",
	})
	if openErr != nil || backend == "" {
		host.Close()
		if openErr != nil {
			return legacy("窗口开不出来（" + openErr.Error() + "）")
		}
		return legacy("这一档没有可用的窗口宿主")
	}
	s.say("加载页已打开（" + backend + "）：" + host.URL() +
		"　引擎在后台启动，就绪后页面自动进入界面")
	s.noteSplashHost(host)
	defer func() { s.noteSplashHost(nil) }()

	holder := struct {
		session *Session
		errText string
	}{}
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
		return nil, fmt.Errorf("引擎没能起来（%s），参考实现在这条路上抛 TypeError"+
			"（ClientSession 缺必填参数）：Go 如实报错", holder.errText)
	}
	if remain := SplashMinShowS - (s.deps.Clock.Monotonic() - started); remain > 0 {
		s.deps.Clock.Sleep(remain)
	}
	appURL := UIURL(session.BaseURL, session.Token)
	host.Ready(appURL)
	if !host.Wait(SplashTimeoutS) {
		s.say("加载页没有被跳转（窗口关掉了？）：界面地址 " + appURL)
		host.Failed("界面已经就绪，但加载页没能自动跳转：请手动打开 " + appURL)
		host.Wait(3.0)
	}
	host.Close()
	session.Window = backend
	return session, nil
}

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
		return "", nil
	}
	d.swapWindow(window, request, timeoutS, minShowS)
	d.Webview.Start() // 阻塞到窗口关闭（生产）
	return WindowNative, nil
}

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

func (d Deps) ensureWindowShown(title string) {
	if !d.Winhost.NativeWindows() {
		return
	}
	d.Threads("deployfix-window-visible", title, func() {
		d.Winhost.ShowHiddenGUIWindow(title)
	})
}

func (d Deps) ForceForeground(window Window) {
	window.OnTop(true) // 短暂置顶，确保不被压在后台
	window.Show()      // 已显示也算幂等
	window.Restore()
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
