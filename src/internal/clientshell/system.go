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

type SystemOptions struct {
	GateEnv      func(string) string
	EngineStart  EngineStarter
	EngineStop   EngineStopFunc
	Capabilities CapabilitiesBuilder
	UpdateCheck  UpdateChecker
	ConfigLoader ConfigLoader
}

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

func systemOSName() string {
	if runtime.GOOS == "windows" {
		return "nt"
	}
	return "posix"
}

// ── 线程 ────────────────────────────────────────────────────────────────────

type systemThread struct{ done chan struct{} }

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

type unavailableWebview struct{}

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

func gatedHTTPProbe(getenv func(string) string) HTTPProbeFunc {
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil},
	}
	return func(url string, timeout float64) (int, []byte, error) {
		if GateClosedNetwork(getenv) {
			return 0, nil, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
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
