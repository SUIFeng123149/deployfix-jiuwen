package clientshell_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/nativewindow"
	"deployfix/src/internal/tray"
)

type closeFakeWindow struct {
	mu      sync.Mutex
	hook    func() bool
	hooked  bool // OnClose 回什么（true = 拦得住）
	html    []string
	closed  bool
	hides   int
	shows   int
	waiting chan struct{}
}

func newCloseFakeWindow(hooked bool) *closeFakeWindow {
	return &closeFakeWindow{hooked: hooked, waiting: make(chan struct{})}
}

func (w *closeFakeWindow) Navigate(string) {}
func (w *closeFakeWindow) SetTitle(string) {}

func (w *closeFakeWindow) SetHTML(html string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.html = append(w.html, html)
	return true
}

func (w *closeFakeWindow) OnClose(fn func() bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.hook = fn
	return w.hooked
}

func (w *closeFakeWindow) Hide() bool {
	w.mu.Lock()
	w.hides++
	w.mu.Unlock()
	return true
}

func (w *closeFakeWindow) Show() bool {
	w.mu.Lock()
	w.shows++
	w.mu.Unlock()
	return true
}

func (w *closeFakeWindow) hideCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hides
}

func (w *closeFakeWindow) showCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.shows
}

func (w *closeFakeWindow) Close() {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.waiting)
	}
	w.mu.Unlock()
}

func (w *closeFakeWindow) Wait() { <-w.waiting }

func (w *closeFakeWindow) HWND() uintptr   { return 0x1234 }
func (w *closeFakeWindow) Backend() string { return nativewindow.BackendName }

func (w *closeFakeWindow) fireClose() bool {
	w.mu.Lock()
	hook := w.hook
	installed := w.hooked
	w.mu.Unlock()
	if hook == nil || !installed {
		w.Close()
		return true
	}
	if hook() {
		w.Close() // 放行
		return true
	}
	return false
}

func (w *closeFakeWindow) hookInstalled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hook != nil
}

func (w *closeFakeWindow) snapshot() (html []string, closed bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string{}, w.html...), w.closed
}

type closeRecorder struct {
	mu        sync.Mutex
	stops     int
	health    []string
	says      []string
	alive     bool // health 探针回什么（true = 引擎还在答）
	stopOK    bool
	stopErr   error
	keepAlive bool
}

func newCloseShell(t *testing.T, recorder *closeRecorder) *clientshell.Shell {
	t.Helper()
	base := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
	deps := base.deps()
	deps.EngineStop = func(map[string]any) (bool, error) {
		recorder.mu.Lock()
		recorder.stops++
		if !recorder.keepAlive {
			recorder.alive = false // 停过之后引擎就不答了（真实现的时序）
		}
		recorder.mu.Unlock()
		return recorder.stopOK, recorder.stopErr
	}
	deps.HTTPProbe = func(url string, timeout float64) (int, []byte, error) {
		recorder.mu.Lock()
		defer recorder.mu.Unlock()
		recorder.health = append(recorder.health, url)
		if recorder.alive {
			return 200, []byte(`{"ok":true}`), nil
		}
		return 0, nil, errCloseProbeRefused
	}
	return clientshell.NewShell(deps, recorder.shellOpts())
}

var errCloseProbeRefused = errors.New("connection refused")

func (r *closeRecorder) shellOpts() clientshell.ShellOptions {
	return clientshell.ShellOptions{Say: func(text string) {
		r.mu.Lock()
		r.says = append(r.says, text)
		r.mu.Unlock()
	}}
}

func (r *closeRecorder) counts() (int, int, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stops, len(r.health), strings.Join(r.says, "\n")
}

func testSession() *clientshell.Session {
	return clientshell.NewSession("http://127.0.0.1:8988", "tok")
}

type trayCapture struct {
	mu    sync.Mutex
	got   tray.Options
	count int
}

// install 直接当 `ShellOptions.TrayIcon` 用（签名一致，省一层包装）。
func (c *trayCapture) install(given tray.Options) (*tray.Icon, error) {
	c.mu.Lock()
	c.got = given
	c.count++
	c.mu.Unlock()
	return &tray.Icon{}, nil
}

func (c *trayCapture) wait(t *testing.T) tray.Options {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		c.mu.Lock()
		count := c.count
		got := c.got
		c.mu.Unlock()
		if count != 0 {
			if count != 1 {
				t.Fatalf("托盘挂了 %d 次（期望 1 次）", count)
			}
			return got
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("托盘没有被挂上（挂了 %d 次）", count)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAwaitWindowCloseKeepsTheEngineWhenNotAsked(t *testing.T) {
	recorder := &closeRecorder{}
	shell := newCloseShell(t, recorder)
	window := newCloseFakeWindow(true)
	go func() { time.Sleep(20 * time.Millisecond); window.Close() }()
	shell.AwaitWindowClose(testSession(), window, clientshell.CloseOptions{StopEngine: false})
	stops, _, _ := recorder.counts()
	if stops != 0 {
		t.Errorf("没要停引擎却调了 EngineStop %d 次", stops)
	}
	if html, _ := window.snapshot(); len(html) != 0 {
		t.Errorf("没要停引擎却换了窗口内容：%v", html)
	}
}

func TestAwaitWindowCloseShowsClosingPageThenStopsEngine(t *testing.T) {
	recorder := &closeRecorder{}
	shell := newCloseShell(t, recorder)
	window := newCloseFakeWindow(true)
	done := make(chan struct{})
	go func() {
		shell.AwaitWindowClose(testSession(), window, clientshell.CloseOptions{StopEngine: true})
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for !window.hookInstalled() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !window.hookInstalled() {
		t.Fatal("关窗钩子一直没装上（`Wait()` 之前必须装）")
	}
	if blocked := !window.fireClose(); !blocked {
		t.Fatal("钩子必须**拦下**这次关窗（回 false），否则窗口一关就画不出关闭动画了")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("收尾没有做完（`Wait()` 一直没返回）")
	}
	html, closed := window.snapshot()
	if len(html) == 0 || !strings.Contains(html[0], "正在关闭引擎") {
		t.Errorf("没有把关闭页画出来：%v", html)
	}
	if !closed {
		t.Error("收尾做完之后必须**自己**把窗口关掉（否则进程退不了）")
	}
	stops, health, says := recorder.counts()
	if stops != 1 {
		t.Errorf("EngineStop 的次数 = %d，期望 1", stops)
	}
	if health == 0 {
		t.Error("没有等引擎真的不答（health 一次都没探）")
	}
	if !strings.Contains(says, "正在关闭引擎") || !strings.Contains(says, "引擎已停止") {
		t.Errorf("日志里缺少关闭那一行：%q", says)
	}
}

func TestAwaitWindowCloseDegradesWhenCloseCannotBeHooked(t *testing.T) {
	recorder := &closeRecorder{}
	shell := newCloseShell(t, recorder)
	window := newCloseFakeWindow(false) // OnClose 回 false：这一档拦不住
	go func() { time.Sleep(20 * time.Millisecond); window.fireClose() }()
	shell.AwaitWindowClose(testSession(), window, clientshell.CloseOptions{StopEngine: true})
	if html, _ := window.snapshot(); len(html) != 0 {
		t.Errorf("拦不住的档不该假装画了关闭页：%v", html)
	}
	stops, health, says := recorder.counts()
	if stops != 1 || health == 0 {
		t.Errorf("拦不住也要把引擎停干净并等它真死：stops=%d health=%d", stops, health)
	}
	if !strings.Contains(says, "没有关闭动画") {
		t.Errorf("没如实说「这一档没有关闭动画」：%q", says)
	}
}

func TestAwaitWindowCloseWithoutOurOwnWindow(t *testing.T) {
	recorder := &closeRecorder{}
	shell := newCloseShell(t, recorder)
	shell.AwaitWindowClose(testSession(), nil, clientshell.CloseOptions{StopEngine: true})
	stops, health, says := recorder.counts()
	if stops != 1 || health == 0 {
		t.Errorf("窗口不归我们时也要停引擎 + 等它真死：stops=%d health=%d", stops, health)
	}
	if !strings.Contains(says, "看不见你关窗") {
		t.Errorf("没如实说「这一档看不见关窗」：%q", says)
	}
}

func TestAwaitWindowCloseHandlesACloseThatHappenedDuringTheSplash(t *testing.T) {
	recorder := &closeRecorder{}
	base := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
	deps := base.deps()
	deps.EngineStop = func(map[string]any) (bool, error) {
		recorder.mu.Lock()
		recorder.stops++
		recorder.alive = false
		recorder.mu.Unlock()
		return true, nil
	}
	deps.HTTPProbe = func(url string, timeout float64) (int, []byte, error) {
		recorder.mu.Lock()
		defer recorder.mu.Unlock()
		recorder.health = append(recorder.health, url)
		return 0, nil, errCloseProbeRefused
	}
	window := newCloseFakeWindow(true)
	shell := clientshell.NewShell(deps, clientshell.ShellOptions{
		Config: map[string]any{}, ConfigGiven: true,
		NativeWindow: func(clientshell.WindowOpenRequest) (nativewindow.Window, error) {
			return window, nil
		},
		Say: func(text string) {
			recorder.mu.Lock()
			recorder.says = append(recorder.says, text)
			recorder.mu.Unlock()
		},
	})
	session := testSession()
	shell.OpenUI(session, "t")
	if !window.hookInstalled() {
		t.Fatal("`OpenUI` 之后窗口上就该有关窗钩子（早期那一枚）")
	}
	if blocked := !window.fireClose(); !blocked {
		t.Fatal("早期钩子也要拦下这次关窗（回 false）")
	}
	done := make(chan struct{})
	go func() {
		shell.AwaitWindowClose(session, shell.NativeWindow(), clientshell.CloseOptions{StopEngine: true})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("加载页阶段关过窗之后，`AwaitWindowClose` 不该再等第二次关窗（会永远挂住）")
	}
	stops, health, says := recorder.counts()
	if stops != 1 || health == 0 {
		t.Errorf("这一档也要停引擎 + 等它真死：stops=%d health=%d", stops, health)
	}
	if !strings.Contains(says, "引擎就绪之前就关了窗") {
		t.Errorf("没如实说「在引擎就绪之前就关了窗」：%q", says)
	}
	if _, closed := window.snapshot(); !closed {
		t.Error("收尾之后窗口要关掉（否则进程退不了）")
	}
}

func TestAwaitWindowCloseReportsTimeoutsHonestly(t *testing.T) {
	recorder := &closeRecorder{alive: true, keepAlive: true} // 引擎永远不答"停"（模拟停不掉）
	shell := newCloseShell(t, recorder)
	shell.AwaitWindowClose(testSession(), nil, clientshell.CloseOptions{
		StopEngine: true, WaitTimeoutS: 0.05,
	})
	_, _, says := recorder.counts()
	if !strings.Contains(says, "超时") {
		t.Errorf("停不掉时必须说超时：%q", says)
	}
}

func (r *closeRecorder) shellOptsWithTray(
	newIcon func(tray.Options) (*tray.Icon, error)) clientshell.ShellOptions {
	opts := r.shellOpts()
	opts.TrayIcon = newIcon
	return opts
}

func TestCloseActionOfReadsTheClientSection(t *testing.T) {
	cases := []struct {
		name     string
		config   map[string]any
		want     string
		wantKnow bool
	}{
		{"没有这一段", map[string]any{}, clientshell.CloseActionTray, true},
		{"空值", map[string]any{"client": map[string]any{"close_action": ""}},
			clientshell.CloseActionTray, true},
		{"tray", map[string]any{"client": map[string]any{"close_action": "tray"}},
			clientshell.CloseActionTray, true},
		{"exit（带空白与大写）", map[string]any{"client": map[string]any{"close_action": " Exit "}},
			clientshell.CloseActionExit, true},
		{"认不出的值 ⇒ 默认 tray 但 known=false",
			map[string]any{"client": map[string]any{"close_action": "minimize"}},
			clientshell.CloseActionTray, false},
	}
	for _, testCase := range cases {
		action, known := clientshell.CloseActionOf(testCase.config)
		if action != testCase.want || known != testCase.wantKnow {
			t.Errorf("%s：得到 (%q, %v)，期望 (%q, %v)",
				testCase.name, action, known, testCase.want, testCase.wantKnow)
		}
	}
}

func TestAwaitWindowCloseTrayHidesAndKeepsTheEngineUntilQuit(t *testing.T) {
	recorder := &closeRecorder{}
	capture := &trayCapture{}
	base := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
	deps := base.deps()
	deps.EngineStop = func(map[string]any) (bool, error) {
		recorder.mu.Lock()
		recorder.stops++
		recorder.alive = false
		recorder.mu.Unlock()
		return true, nil
	}
	deps.HTTPProbe = func(url string, timeout float64) (int, []byte, error) {
		recorder.mu.Lock()
		defer recorder.mu.Unlock()
		recorder.health = append(recorder.health, url)
		return 0, nil, errCloseProbeRefused
	}
	opts := recorder.shellOpts()
	var diagMu sync.Mutex
	var diagConfig map[string]any
	diagCalls := 0
	opts.DiagExport = func(config map[string]any) (string, string, error) {
		diagMu.Lock()
		diagCalls++
		diagConfig = config
		diagMu.Unlock()
		return "/tmp/deployfix-diag-x.zip", "3 个文件（约 2 KB）", nil
	}
	opts.TrayIcon = capture.install
	shell := clientshell.NewShell(deps, opts)
	window := newCloseFakeWindow(true)
	done := make(chan struct{})
	go func() {
		shell.AwaitWindowClose(testSession(), window,
			clientshell.CloseOptions{Action: clientshell.CloseActionTray})
		close(done)
	}()
	got := capture.wait(t)
	if window.hideCount() != 0 {
		t.Errorf("进入托盘模式**不等于**用户关过窗 ⇒ 不许自己把窗口藏起来（Hide 调了 %d 次）",
			window.hideCount())
	}
	if _, closed := window.snapshot(); closed {
		t.Error("tray 档**不许**把窗口关掉（关了就再也叫不回来了）")
	}
	if stops, _, _ := recorder.counts(); stops != 0 {
		t.Errorf("还在托盘里就把引擎停了 %d 次（用户要的是「引擎继续在后台跑」）", stops)
	}
	if got.Actions.Open == nil {
		t.Fatal("托盘菜单的「打开界面」没有接上（那一项会点了没反应）")
	}
	if got.Actions.Diag == nil {
		t.Fatal("托盘菜单的「导出诊断包」没有接上（那一项会点了没反应）")
	}
	if got.Actions.Quit == nil {
		t.Fatal("托盘菜单的「退出妙手」没有接上（那一项会点了没反应）")
	}
	got.Actions.Open()
	if window.showCount() != 1 {
		t.Errorf("托盘里的「打开界面」要把窗口叫回来（Show 调了 %d 次）", window.showCount())
	}
	got.Actions.Diag()
	diagMu.Lock()
	calls := diagCalls
	cfg := diagConfig
	diagMu.Unlock()
	if calls != 1 {
		t.Errorf("托盘里的「导出诊断包」要调一次生产闭包（调了 %d 次）", calls)
	}
	if cfg == nil {
		t.Error("「导出诊断包」没把壳正在用的配置递下去（生产闭包要按它脱敏/收集）")
	}
	_, _, saysAfterDiag := recorder.counts()
	if !strings.Contains(saysAfterDiag, "诊断包：/tmp/deployfix-diag-x.zip") ||
		!strings.Contains(saysAfterDiag, "3 个文件") {
		t.Errorf("「导出诊断包」没把落点与摘要如实说出来：%q", saysAfterDiag)
	}
	got.Actions.Quit()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("点「退出妙手」之后收尾没有做完")
	}
	stops, health, says := recorder.counts()
	if stops != 1 || health == 0 {
		t.Errorf("「退出妙手」必须停引擎并等它真死：stops=%d health=%d", stops, health)
	}
	if _, closed := window.snapshot(); !closed {
		t.Error("收尾之后窗口要关掉（否则进程退不了）")
	}
	if html, _ := window.snapshot(); len(html) != 0 {
		t.Errorf("tray 档的收尾在托盘里发生，不该画「正在关闭引擎」那一页：%v", html)
	}
	if !strings.Contains(says, "托盘已就绪") {
		t.Errorf("没如实说「托盘已就绪、关窗只收进通知区」：%q", says)
	}
	if strings.Contains(says, "引擎就绪之前就关了窗") {
		t.Error("这一档没有关过窗（只是进入了托盘模式）⇒ 不许走「加载页阶段关窗」那条路")
	}
}

func TestTrayModeHidesTheWindowOnlyWhenTheUserClosesIt(t *testing.T) {
	recorder := &closeRecorder{}
	base := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
	deps := base.deps()
	window := newCloseFakeWindow(true)
	created := 0
	opts := recorder.shellOpts()
	opts.NativeWindow = func(clientshell.WindowOpenRequest) (nativewindow.Window, error) {
		return window, nil
	}
	opts.TrayIcon = func(tray.Options) (*tray.Icon, error) {
		created++
		return &tray.Icon{}, nil
	}
	shell := clientshell.NewShell(deps, opts)
	session := testSession()
	shell.OpenUI(session, "t")
	if window.hideCount() != 0 {
		t.Fatal("`OpenUI` 之后不该已经藏过窗口")
	}
	if blocked := !window.fireClose(); !blocked {
		t.Fatal("早期钩子要拦下关窗（回 false）")
	}
	if window.hideCount() != 1 {
		t.Errorf("用户点 X ⇒ 窗口要**藏**起来（Hide 调了 %d 次）", window.hideCount())
	}
	if _, closed := window.snapshot(); closed {
		t.Error("托盘模式不许把关窗当成退出（窗口被关掉就再也叫不回来了）")
	}
	_, _, says := recorder.counts()
	if !strings.Contains(says, "已收进托盘") {
		t.Errorf("没如实说「已收进托盘」：%q", says)
	}
	if created != 0 {
		t.Errorf("这一条走的是早期钩子（托盘图标要到 `AwaitWindowClose` 才挂）⇒ 不该在这里挂：%d", created)
	}
}

func TestAwaitWindowCloseTrayWithoutATrayKeepsTheEngine(t *testing.T) {
	recorder := &closeRecorder{}
	shell := newCloseShell(t, recorder) // shellOpts 里没有 TrayIcon
	window := newCloseFakeWindow(true)
	go func() { time.Sleep(20 * time.Millisecond); window.fireClose() }()
	shell.AwaitWindowClose(testSession(), window,
		clientshell.CloseOptions{Action: clientshell.CloseActionTray})
	stops, _, says := recorder.counts()
	if stops != 0 {
		t.Errorf("没有托盘也不许偷偷停引擎（用户选的是「收进托盘」）：停了 %d 次", stops)
	}
	if !strings.Contains(says, "没有托盘") || !strings.Contains(says, "引擎继续在后台跑") {
		t.Errorf("没如实说「没有托盘、引擎继续跑」：%q", says)
	}
	if window.hideCount() != 0 {
		t.Error("没有托盘就**不许**把窗口藏起来（那会变成一个看不见也退不出的进程）")
	}
}

func TestTrayDiagStaysLoudWhenNotWired(t *testing.T) {
	recorder := &closeRecorder{}
	base := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
	deps := base.deps()
	deps.EngineStop = func(map[string]any) (bool, error) { return true, nil }
	deps.HTTPProbe = func(string, float64) (int, []byte, error) { return 0, nil, errCloseProbeRefused }
	var capture trayCapture
	opts := recorder.shellOpts()
	opts.TrayIcon = capture.install
	shell := clientshell.NewShell(deps, opts)
	window := newCloseFakeWindow(true)
	done := make(chan struct{})
	go func() {
		shell.AwaitWindowClose(testSession(), window,
			clientshell.CloseOptions{Action: clientshell.CloseActionTray})
		close(done)
	}()
	got := capture.wait(t)
	got.Actions.Diag()
	_, _, says := recorder.counts()
	if !strings.Contains(says, "导出诊断包：这一档没有接线") {
		t.Errorf("没接线时要如实说「没接线」（不许静默什么也不做）：%q", says)
	}
	got.Actions.Quit()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("点「退出妙手」之后收尾没有做完")
	}
}

func TestTrayDiagStaysLoudOnFailure(t *testing.T) {
	recorder := &closeRecorder{}
	base := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
	deps := base.deps()
	deps.EngineStop = func(map[string]any) (bool, error) { return true, nil }
	deps.HTTPProbe = func(string, float64) (int, []byte, error) { return 0, nil, errCloseProbeRefused }
	var capture trayCapture
	opts := recorder.shellOpts()
	opts.DiagExport = func(map[string]any) (string, string, error) {
		return "", "", errCloseProbeRefused
	}
	opts.TrayIcon = capture.install
	shell := clientshell.NewShell(deps, opts)
	window := newCloseFakeWindow(true)
	done := make(chan struct{})
	go func() {
		shell.AwaitWindowClose(testSession(), window,
			clientshell.CloseOptions{Action: clientshell.CloseActionTray})
		close(done)
	}()
	got := capture.wait(t)
	got.Actions.Diag()
	_, _, says := recorder.counts()
	if !strings.Contains(says, "导出诊断包失败：") {
		t.Errorf("导出失败时要如实报错（参考实现 here 是静默吞，Go 侧不吞）：%q", says)
	}
	if !strings.Contains(says, "deployfix diag") {
		t.Errorf("报错时要给一条出路（用 `deployfix diag` 再试一次）：%q", says)
	}
	got.Actions.Quit()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("点「退出妙手」之后收尾没有做完")
	}
}

func TestAwaitWindowCloseExitActionStopsTheEngine(t *testing.T) {
	recorder := &closeRecorder{}
	base := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
	deps := base.deps()
	deps.EngineStop = func(map[string]any) (bool, error) {
		recorder.mu.Lock()
		recorder.stops++
		recorder.alive = false
		recorder.mu.Unlock()
		return true, nil
	}
	deps.HTTPProbe = func(url string, timeout float64) (int, []byte, error) {
		recorder.mu.Lock()
		defer recorder.mu.Unlock()
		recorder.health = append(recorder.health, url)
		return 0, nil, errCloseProbeRefused
	}
	shell := clientshell.NewShell(deps, recorder.shellOpts())
	window := newCloseFakeWindow(true)
	go func() { time.Sleep(20 * time.Millisecond); window.fireClose() }()
	shell.AwaitWindowClose(testSession(), window,
		clientshell.CloseOptions{Action: clientshell.CloseActionExit})
	stops, health, _ := recorder.counts()
	if stops != 1 || health == 0 {
		t.Errorf("`exit` 动作要停引擎 + 等它真死（stops=%d health=%d）", stops, health)
	}
}

func TestCloseActionReaderIsConsultedAtCloseTime(t *testing.T) {
	recorder := &closeRecorder{}
	base := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
	deps := base.deps()
	reads := 0
	opts := recorder.shellOpts()
	opts.CloseActionReader = func() (string, bool) {
		reads++
		return clientshell.CloseActionExit, true // 关窗那一刻读到的是 exit
	}
	window := newCloseFakeWindow(true)
	shell := clientshell.NewShell(deps, opts)
	go func() { time.Sleep(20 * time.Millisecond); window.fireClose() }()
	shell.AwaitWindowClose(testSession(), window, clientshell.CloseOptions{})
	if reads == 0 {
		t.Error("关窗那一刻没有重读配置（`CloseActionReader` 一次都没被调）")
	}
	if html, _ := window.snapshot(); len(html) == 0 {
		t.Error("Reader 回 exit ⇒ 该走「彻底退出」那条（画关闭页 + 停引擎）")
	}
}
