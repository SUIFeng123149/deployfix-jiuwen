package clientshell

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"

	"deployfix/src/internal/winhost"
)

// 生产装配 —— 把 `Deps` 的十五个注入点接上真实现，或（做不了的那几个）接上**响亮的**
// 未迁移实现。
//
// # 有意差异（登记在 docs §13.8）
//
//   - **第 ① 档（pywebview）生产不可用**：Go 没有 `webview` 绑定 ⇒ `Available()` 如实回
//     false，降级链自动落到第 ② / ③ 档。这正是 `client.py` 设计降级链的意图
//     （"装不上 GUI 依赖也能用"），**不是**假装有一个原生窗。
//   - **health 探活不走系统代理**：参考实现用 `urllib.request.urlopen`（会读 `http_proxy`），
//     Go 侧对 `127.0.0.1` **直连**（`Proxy: nil`）—— 本机的代理（Clash 之类）会把这一次
//     本机探活带到沟里（工作区 `AGENTS.md` §2 实测过）。与 `internal/engine` 的
//     `HTTPGet`（`trust_env=False`）同一口径。
//   - **错误文本是缝合点**：参考实现把 `type(exc).__name__` 与 `str(exc)` 写进用户可见文案
//     （"原生窗口不可用（RuntimeError: …），改用系统浏览器"）。Go 的 `error` 没有"类名"
//     这个概念 ⇒ 生产给最接近的归类名。金标那一侧注入**参考实现真正会给出的**类名与正文
//     （所以它冻的是**模板**）。
//   - **`ConfigLoader` 的错误一律回落空表**：参考实现只抓 `ConfigError`；Go 侧没有这个类型
//     （`internal/config` 回的是普通 error）⇒ 统一按"读不到就用空配置"处理。

// SystemOptions 生产装配里"由调用方决定"的那几个上层钩子。
//
// **为什么不在这里直接接 `internal/engine` / `internal/capabilities` / `internal/release` /
// `internal/config`**：它们的生产装配各有一长串自己的选项（`engine.SystemOptions.Version` /
// `capabilities.SystemOptions` 的十来个探测面 …），而**壳只是它们的调用方**。这一轮不许碰
// `internal/cli`（那才是"把这几条线接起来"的地方）⇒ 缺省给**响亮**的未迁移实现，
// 由 CLI 那一块传进来。判据：**绝不给一个"静默返回成功值"的桩**。
type SystemOptions struct {
	// GateEnv 读闸门（nil → `os.Getenv`）。
	GateEnv func(string) string
	// 下面五个都是"上层钩子"：nil → `NotMigratedError`（点名该去哪儿接）。
	EngineStart  EngineStarter
	EngineStop   EngineStopFunc
	Capabilities CapabilitiesBuilder
	UpdateCheck  UpdateChecker
	ConfigLoader ConfigLoader
}

// System 是**生产用**的 `Deps`。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	deps := Deps{
		Threads:      systemThreadStarter,
		Webview:      unavailableWebview{},
		Winhost:      systemWinhost{deps: winhost.System()},
		Browser:      gatedBrowser(getenv),
		Foreground:   systemForeground(),
		Clock:        systemClock{start: time.Now()},
		HTTPProbe:    gatedHTTPProbe(getenv),
		EngineStart:  orNotMigratedStarter(opts.EngineStart, "起引擎", "`deployfix.engine.start`", "internal/engine"),
		EngineStop:   orNotMigratedStop(opts.EngineStop, "停引擎", "`deployfix.engine.stop`", "internal/engine"),
		Capabilities: orNotMigratedCaps(opts.Capabilities, "能力表", "`deployfix.capabilities.build_capabilities`", "internal/capabilities"),
		UpdateCheck:  orNotMigratedUpdate(opts.UpdateCheck, "更新检查", "`deployfix.release.check_update`", "internal/release"),
		ConfigLoader: orNotMigratedConfig(opts.ConfigLoader, "读配置", "`deployfix.config.load_config`", "internal/config"),
		Tray:         notMigratedTray,
		OSName:       systemOSName,
		GateEnv:      getenv,
	}
	deps.Require()
	return deps
}

// systemOSName 对应 `os.name`（Windows → `nt`，其余 → `posix`）。
func systemOSName() string {
	if runtime.GOOS == "windows" {
		return "nt"
	}
	return "posix"
}

// ── 线程 ────────────────────────────────────────────────────────────────────

type systemThread struct{ done chan struct{} }

// Join 对应 `thread.join(timeout)`（`timeout <= 0` 与 Python 一样**立即返回**）。
func (t *systemThread) Join(timeout float64) {
	if timeout <= 0 {
		return
	}
	select {
	case <-t.done:
	case <-time.After(time.Duration(timeout * float64(time.Second))):
	}
}

// systemThreadStarter 起一个真后台线程（goroutine），名字与参数只用于日志/诊断。
func systemThreadStarter(name string, arg string, run func()) ThreadHandle {
	handle := &systemThread{done: make(chan struct{})}
	go func() {
		defer close(handle.done)
		run()
	}()
	return handle
}

// ── 时钟 ────────────────────────────────────────────────────────────────────

type systemClock struct{ start time.Time }

// Monotonic 对应 `time.monotonic()`（不受改系统时间影响）。
func (c systemClock) Monotonic() float64 { return time.Since(c.start).Seconds() }

// Sleep 对应 `time.sleep(seconds)`。
func (c systemClock) Sleep(seconds float64) {
	if seconds <= 0 {
		return
	}
	time.Sleep(time.Duration(seconds * float64(time.Second)))
}

// ── 原生窗（**生产不可用**，如实说）──────────────────────────────────────────

type unavailableWebview struct{}

// Available **如实回 false**：Go 侧没有 webview 绑定（见 notmigrated.go ①）。
func (unavailableWebview) Available() bool { return false }

// CreateWindow 不该被走到（`Available()==false` 时降级链不会调它）；真被调到就响亮报错。
func (unavailableWebview) CreateWindow(title string, width int, height int,
	minWidth int, minHeight int) (Window, error) {
	return nil, &NotMigratedError{
		What:  "真 pywebview 原生窗（第 ① 档）",
		Where: "`client._open_window` / `webview.create_window`",
		Why:   "Go 侧没有 webview 绑定（见 notmigrated.go）",
	}
}

// Start 对应 `webview.start()`（没有原生窗就没有事件循环可进）。
func (unavailableWebview) Start() {}

// ── winhost ─────────────────────────────────────────────────────────────────

type systemWinhost struct{ deps winhost.Deps }

func (w systemWinhost) EnsureHiddenConsole() { winhost.EnsureHiddenConsole(w.deps) }

func (w systemWinhost) ShowHiddenGUIWindow(title string) {
	winhost.ShowHiddenGUIWindow(w.deps, winhost.ShowWindowOptions{Title: title})
}

func (w systemWinhost) NativeWindows() bool { return winhost.NativeWindows(w.deps) }

// ── 浏览器（第 ② 档；**挂子进程闸门**）──────────────────────────────────────

// gatedBrowser 打开系统浏览器。闸门关着时**进门第一步**就如实回"这一步没做"，
// 并且**一个进程都不起**（哨兵恒 0）。
func gatedBrowser(getenv func(string) string) BrowserOpener {
	return func(url string) (bool, error) {
		if GateClosedSubprocess(getenv) {
			return false, ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		argv := browserCommand(url)
		if len(argv) == 0 {
			return false, nil
		}
		// 打开系统浏览器必须**非阻塞**（等 `xdg-open`/`rundll32` 退出等于等用户关掉浏览器），
		// 而 `proc.RunText` 是阻塞式捕获输出。这一处不读输出、不需要隐藏控制台、也不需要超时
		// —— 三件事一件都用不上（见 docs §13.8 有意差异）。
		//
		// ⚠ 标记必须落在**调用行或紧邻的上一行**：`TestNoBareExecOutsideProcPackage` 只看这两行，
		// 把 `//proc-allow-exec:` 写在多行注释的**第一行**（中间还隔着解释行）守卫是**不认**的
		// —— 合并轮全量闸门实测红过一次。
		//proc-allow-exec: 打开系统浏览器必须非阻塞（不读输出 / 不需要隐藏控制台 / 不需要超时）
		command := exec.Command(argv[0], argv[1:]...)
		command.Stdout = io.Discard
		command.Stderr = io.Discard
		if err := command.Start(); err != nil {
			return false, err
		}
		return true, nil
	}
}

// browserCommand 是 `webbrowser.open(url)` 的平台对位（各平台的"系统默认程序"）。
func browserCommand(url string) []string {
	switch runtime.GOOS {
	case "windows":
		return []string{"rundll32", "url.dll,FileProtocolHandler", url}
	case "darwin":
		return []string{"open", url}
	default:
		return []string{"xdg-open", url}
	}
}

// ── health 探活（**挂出网闸门**）────────────────────────────────────────────

// gatedHTTPProbe 探一次本机 URL。闸门关着时**进门第一步**就如实回"这一步没做"，
// 并且**一次连接都不发**（哨兵恒 0）。
func gatedHTTPProbe(getenv func(string) string) HTTPProbeFunc {
	client := &http.Client{
		// **不走系统代理**：这是本机探活（见文件头"有意差异"）。
		Transport: &http.Transport{Proxy: nil},
	}
	return func(url string, timeout float64) (int, []byte, error) {
		if GateClosedNetwork(getenv) {
			return 0, nil, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		// 超时**逐次请求传**，不改共享的 client.Timeout。
		//
		// 2026-11-03：这里原来是 `client.Timeout = …` 再 `client.Get`。客户端是闭包里
		// 共享的，而 `EngineHealthOK` 同时被就绪轮询与关闭流程调用 ⇒ 两个 goroutine 会
		// 一个写一个读同一个字段（数据竞争；`-race` 目前没红只是因为调用点恰好串行）。
		// 改成 context 之后，超时是**这次请求**的属性，不再有跨调用的状态。
		ctx, cancel := context.WithTimeout(context.Background(),
			time.Duration(timeout*float64(time.Second)))
		defer cancel()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return 0, nil, err
		}
		response, err := client.Do(request)
		if err != nil {
			return 0, nil, err
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(response.Body, 200))
		if err != nil {
			return response.StatusCode, nil, err
		}
		return response.StatusCode, body, nil
	}
}

// ── 未迁移的四个"上层钩子" ──────────────────────────────────────────────────
//
// 它们**不返回成功值**：调用方（`Shell.StartEngine` 等）拿到的是非 nil error，
// 会原样变成用户可见的"这一步没做"。

func notMigrated(what string, where string, target string) *NotMigratedError {
	return &NotMigratedError{
		What:  what,
		Where: where,
		Why:   "本层只装配原语；上层钩子由 CLI 接线（`" + target + "`）—— 没接就响亮报，不静默成功",
	}
}

func orNotMigratedStarter(custom EngineStarter, what string, where string,
	target string) EngineStarter {
	if custom != nil {
		return custom
	}
	return func(map[string]any) (EngineInfo, error) { return nil, notMigrated(what, where, target) }
}

func orNotMigratedStop(custom EngineStopFunc, what string, where string,
	target string) EngineStopFunc {
	if custom != nil {
		return custom
	}
	return func(map[string]any) (bool, error) { return false, notMigrated(what, where, target) }
}

func orNotMigratedCaps(custom CapabilitiesBuilder, what string, where string,
	target string) CapabilitiesBuilder {
	if custom != nil {
		return custom
	}
	return func(map[string]any) (map[string]any, error) { return nil, notMigrated(what, where, target) }
}

func orNotMigratedUpdate(custom UpdateChecker, what string, where string,
	target string) UpdateChecker {
	if custom != nil {
		return custom
	}
	return func(map[string]any) (any, error) { return nil, notMigrated(what, where, target) }
}

func orNotMigratedConfig(custom ConfigLoader, what string, where string,
	target string) ConfigLoader {
	if custom != nil {
		return custom
	}
	return func() (map[string]any, error) { return nil, notMigrated(what, where, target) }
}

// notMigratedTray 托盘（pystray 是可选依赖，且是 GUI 事件循环）。
func notMigratedTray(session *Session, shell *Shell, block bool) (bool, error) {
	return false, &NotMigratedError{
		What:  "pystray 托盘",
		Where: "`client._run_tray`（打开界面 / 导出诊断包 / 退出）",
		Why:   "可选依赖 + GUI 事件循环；Go 侧没有对位实现（见 notmigrated.go）",
	}
}
