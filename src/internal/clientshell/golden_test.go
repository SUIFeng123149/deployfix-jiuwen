package clientshell_test

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/pyjson"
)

// `clientshell` 金标重放（P4 第四块）——**一个文件里重放两个模块**：
// `client.py`（`internal/clientshell`）与 `client_packaging.py`（`internal/packaging`
// 的客户端产物面）。它们共用**同一份假件**，所以合在一个域里。
//
// 冻的是（判据 → 冻住的到底是什么）：
//
//  1. **降级链三档**（`cl_open_ui_*` / `cl_run_*`）：原生窗 → 系统浏览器 → **只打印 URL**；
//     每一档的判据（`backend` / `session.window`）与给用户看的那几句 `say` 文案。
//  2. **引擎 URL 发现**（`cl_ui_url` / `cl_engine_health_ok_*` / `cl_run_windowed_ok` 的
//     `win_load_url` / `cl_open_ui_real`）：token 查询参数、health 探活（200 + JSON）、
//     **切进界面时用的那个 URL**。
//  3. **启动器流程**（`cl_run_windowed_*` / `cl_open_window_direct_*` / `cl_force_foreground_*`）：
//     窗口优先流程的四条出口、splash 轮询与 `min_show_s`、前台化的调用次序（含 Windows 那一段）。
//  4. **客户端产物**（`cp_*`）：`client.spec` 全文、`client-bundle.json` 的字节、
//     资产遍历口径、PyInstaller argv、冒烟两条命令与 env、zip 落点。
//  5. **产物命名矩阵**（`cp_artifact_matrix`）：`deployfix-client-<平台>-<架构>-<版本>.zip` 一族、
//     `dist/artifacts/` vs `dist/build/`、**老键别名读取侧仍认**。
//
// **注入面与 regen.py 一一对应**（字段名与顺序以 regen 侧为准；Go 侧多记一个字段 = 每条用例都红）：
// 假 `webbrowser` / **同步**假 `threading` / 假 `winhost` / 假 `os` / 假 `config.load_config` /
// 假 `urllib`（`urlopen`）/ 假 `webview`（不真建窗）/ 假时钟（`sleep` 进 calls、`monotonic` 不进）/
// 假 `ctypes`（Windows 前台化）/ 假 `Path`（读写两面）/ 假 `shutil.which` / 假 `subprocess.run` /
// 假 `sys` / 固定 `__file__` 与 `__version__` / 假 `artifacts._platform` / 假 `packaging.zip_bundle`。
//
// **`GateEnv` 一律"全开"**：金标重放走的是**注入的假件**，生产闸门由 `assembly_test.go`
// 的哨兵单测单独钉（别在金标里验闸门）。
func TestGoldenClientshell(t *testing.T) {
	// 与 cases.json 对账：改完 cases.json 记得同步改这里（少一条就是"用例被静默丢掉"）。
	const wantCases = 79

	cases, expected, err := golden.Load("clientshell")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = expandClientshellCase(cases)
	allowed, err := golden.LoadAllowed("clientshell")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := maskClientshellResult(runClientshellCase(t, c))
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenClientshell(wantCanon, 1600), shortenClientshell(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenClientshell(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧两步（**照抄这个次序**）：
//
//	① `live_expand(case, home)` —— `<LIVE_HOME>` / `<REAL_HOME>` 都展开成固定的
//	   `/home/tester`（后者在参考侧展开成"跑 regen 那台机器"的真 home，掩码之后同样是 `<HOME>`）；
//	② `_mask_obj(结果, home)` —— 把展开后的真值掩码回 `<HOME>`。
func expandClientshellCase(cases *pyjson.Object) *pyjson.Object {
	return mapClientshellText(cases, func(text string) string {
		return strings.NewReplacer("<LIVE_HOME>", clientshellGoldenHome,
			"<REAL_HOME>", clientshellGoldenHome).Replace(text)
	})
}

func maskClientshellResult(value any) any {
	return mapClientshellAny(value, func(text string) string {
		return strings.ReplaceAll(text, clientshellGoldenHome, "<HOME>")
	})
}

func mapClientshellText(value any, rewrite func(string) string) *pyjson.Object {
	obj, ok := value.(*pyjson.Object)
	if !ok || obj == nil {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(rewrite(field.Key), mapClientshellAny(field.Value, rewrite))
	}
	return out
}

func mapClientshellAny(value any, rewrite func(string) string) any {
	switch typed := value.(type) {
	case string:
		return rewrite(typed)
	case *pyjson.Object:
		return mapClientshellText(typed, rewrite)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, mapClientshellAny(item, rewrite))
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, item := range typed {
			out[key] = mapClientshellAny(item, rewrite)
		}
		return out
	}
	return value
}

// clientshellGoldenHome 是 regen 侧那个固定 home（`cases.json` 的 `home` 字段）。
const clientshellGoldenHome = "/home/tester"

// ── 假件 ────────────────────────────────────────────────────────────────────

// fake 是这一域的假机器（与 regen.py 的注入面一一对应）。
type fake struct {
	calls []*pyjson.Object
	said  []string
	// 文件系统
	files    map[string]string
	dirs     map[string]bool
	glob     map[string][]string
	statFail map[string]bool
	// 子进程 / which / access / env
	runs     map[string]fakeRunResult
	runRaise map[string]bool
	which    map[string]string
	access   map[string]bool
	env      map[string]string
	// 时钟
	now   float64
	stamp string
	// 机器
	osname, cwd, home, executable, system, machineName, moduleFile, version string
	nativeWindows                                                           bool
	hwnd                                                                    int
	// health
	status, healthSeq []int
	healthBody        string
	healthRaise       bool
	healthSeen        int
	// webview / 浏览器 / 托盘 / 更新 / 引擎
	webviewPresent, webviewCreateRaises bool
	windowMode                          string
	browserOK, browserRaise             bool
	trayMode, updateMode                string
	updatePayload                       *pyjson.Object
	engineBase, engineToken             string
	engineLogPath, engineRaise          string
	config                              map[string]any
	configErr                           bool
	caps                                map[string]any
}

func (f *fake) rec(op string, payload ...any) {
	switch len(payload) {
	case 0:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, true)))
	case 1:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, payload[0])))
	default:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, payload)))
	}
}

// ── 假 Path ─────────────────────────────────────────────────────────────────

func (f *fake) fileText(path string) (string, bool) {
	text, ok := f.files[path]
	return text, ok
}

// ── clientshell.Deps 的各路假件 ─────────────────────────────────────────────

func (f *fake) threadStarter(name string, arg string, run func()) clientshell.ThreadHandle {
	f.rec("thread", name, arg)
	run() // **同步跑**：真线程的交错顺序不可复现（见 regen.py 文件头口径 ②）
	return fakeThread{f: f, name: name}
}

type fakeThread struct {
	f    *fake
	name string
}

func (t fakeThread) Join(timeout float64) { t.f.rec("thread_join", t.name, timeout) }

func (f *fake) Available() bool { return f.webviewPresent }

func (f *fake) CreateWindow(title string, width int, height int, minWidth int,
	minHeight int) (clientshell.Window, error) {
	f.rec("create_window", title, width, height, []any{minWidth, minHeight})
	if f.webviewCreateRaises {
		return nil, errors.New("RuntimeError: 建窗失败")
	}
	return &fakeWindow{f: f}, nil
}

func (f *fake) Start() { f.rec("webview_start") }

type fakeWindow struct{ f *fake }

func (w *fakeWindow) OnTop(value bool)   { w.f.rec("win_on_top", value) }
func (w *fakeWindow) Show()              { w.f.rec("win_show") }
func (w *fakeWindow) Restore()           { w.f.rec("win_restore") }
func (w *fakeWindow) LoadURL(url string) { w.f.rec("win_load_url", url) }
func (w *fakeWindow) Resize(width int, height int) {
	w.f.rec("win_resize", width, height)
}
func (w *fakeWindow) EvaluateJS(script string) { w.f.rec("win_evaluate_js", script) }
func (w *fakeWindow) HWND() int                { return w.f.hwnd }

func (f *fake) EnsureHiddenConsole() { f.rec("ensure_hidden_console") }

func (f *fake) ShowHiddenGUIWindow(title string) { f.rec("show_hidden_gui_window", title) }

func (f *fake) NativeWindows() bool { return f.nativeWindows }

func (f *fake) browserOpen(url string) (bool, error) {
	f.rec("browser_open", url)
	if f.browserRaise {
		return false, errors.New("OSError: no browser")
	}
	return f.browserOK, nil
}

func (f *fake) AcquireDLL(name string)       { f.rec("windll", name) }
func (f *fake) ShowWindow(hwnd int, cmd int) { f.rec("user32_show_window", hwnd, cmd) }
func (f *fake) SetForegroundWindow(hwnd int) { f.rec("user32_set_foreground", hwnd) }

func (f *fake) Monotonic() float64 { return f.now } // **取值原语：不进 calls**

func (f *fake) Sleep(seconds float64) {
	f.rec("sleep", seconds)
	f.now += seconds
}

func (f *fake) httpProbe(url string, timeout float64) (int, []byte, error) {
	f.rec("urlopen", url, timeout)
	if f.healthRaise {
		return 0, nil, errors.New("URLError: probe failed")
	}
	status := 0
	if len(f.healthSeq) > 0 {
		index := f.healthSeen
		f.healthSeen++
		if index < len(f.healthSeq) {
			status = f.healthSeq[index]
		} else {
			status = f.healthSeq[len(f.healthSeq)-1]
		}
	}
	return status, []byte(f.healthBody), nil
}

type fakeEngineInfo struct {
	baseURL string
	token   string
}

func (i fakeEngineInfo) BaseURL() string { return i.baseURL }
func (i fakeEngineInfo) Token() string   { return i.token }

func (f *fake) engineStart(config map[string]any) (clientshell.EngineInfo, error) {
	f.rec("start_engine", config)
	if f.engineRaise != "" {
		return nil, errors.New("RuntimeError: " + f.engineRaise)
	}
	return fakeEngineInfo{baseURL: f.engineBase, token: f.engineToken}, nil
}

func (f *fake) engineStop(config map[string]any) (bool, error) {
	f.rec("stop_engine")
	return false, nil
}

func (f *fake) capabilities(config map[string]any) (map[string]any, error) {
	f.rec("capabilities", config)
	return f.caps, nil
}

func (f *fake) updateCheck(config map[string]any) (any, error) {
	f.rec("check_update", config)
	switch f.updateMode {
	case "raise":
		return nil, errors.New("RuntimeError: 更新服务不可用")
	case "info":
		return f.updatePayload, nil
	}
	return nil, nil
}

func (f *fake) tray(session *clientshell.Session, shell *clientshell.Shell,
	block bool) (bool, error) {
	f.rec("tray_runner", block)
	switch f.trayMode {
	case "raise":
		return false, errors.New("RuntimeError: pystray 不可用")
	case "false":
		return false, nil
	}
	return true, nil
}

func (f *fake) loadConfig() (map[string]any, error) {
	f.rec("load_config")
	if f.configErr {
		return nil, errors.New("ConfigError: 配置坏了")
	}
	return f.config, nil
}

// deps 组装这一域的 `clientshell.Deps`（GateEnv **全开**）。
func (f *fake) deps() clientshell.Deps {
	return clientshell.Deps{
		Threads:      f.threadStarter,
		Webview:      f,
		Winhost:      f,
		Browser:      f.browserOpen,
		Foreground:   f,
		Clock:        f,
		HTTPProbe:    f.httpProbe,
		EngineStart:  f.engineStart,
		EngineStop:   f.engineStop,
		Capabilities: f.capabilities,
		UpdateCheck:  f.updateCheck,
		Tray:         f.tray,
		ConfigLoader: f.loadConfig,
		OSName:       func() string { return f.osname },
		GateEnv:      func(string) string { return "1" },
	}
}

// ── client_packaging 面的假件 ───────────────────────────────────────────────

func (f *fake) IsFile(path string) bool {
	f.rec("is_file", path)
	_, ok := f.files[path]
	return ok
}

func (f *fake) IsDir(path string) bool {
	f.rec("is_dir", path)
	return f.dirs[path]
}

func (f *fake) Exists(path string) bool {
	f.rec("exists", path)
	if _, ok := f.files[path]; ok {
		return true
	}
	return f.dirs[path]
}

func (f *fake) Stat(path string) (packaging.FileStat, error) {
	f.rec("stat", path)
	text, ok := f.files[path]
	if !ok || f.statFail[path] {
		return packaging.FileStat{}, errors.New("FileNotFoundError: 2")
	}
	return packaging.FileStat{Size: int64(len([]byte(text)))}, nil
}

func (f *fake) ReadText(path string) (string, error) {
	f.rec("read_text", path)
	text, ok := f.files[path]
	if !ok {
		return "", errors.New("FileNotFoundError: 2")
	}
	return text, nil
}

func (f *fake) Rglob(base string, pattern string) []string {
	f.rec("rglob", base, pattern)
	return append([]string{}, f.glob[base+"\x00"+pattern]...)
}

func (f *fake) Glob(base string, pattern string) []string {
	f.rec("glob", base, pattern)
	return append([]string{}, f.glob[base+"\x00"+pattern]...)
}

func (f *fake) Resolve(path string) string {
	f.rec("resolve", path)
	return resolveFakePath(path, f.cwd)
}

func (f *fake) Access(path string, mode int) bool {
	f.rec("access", path, mode)
	return f.access[path]
}

func (f *fake) MkdirAll(path string) error {
	f.rec("mkdir", path, true, true)
	f.dirs[path] = true
	return nil
}

func (f *fake) WriteText(path string, text string) error {
	f.rec("write_text", path, text)
	f.files[path] = text
	return nil
}

func (f *fake) whichPath(name string) string {
	f.rec("which", name)
	return f.which[name]
}

type fakeRunResult struct {
	code           int
	stdout, stderr string
}

func (f *fake) run(argv []string, opts packaging.RunOptions) (*packaging.RunResult, error) {
	items := make([]any, 0, len(argv))
	for _, item := range argv {
		items = append(items, item)
	}
	timeout := any(nil)
	if opts.TimeoutSeconds != nil {
		timeout = *opts.TimeoutSeconds
	}
	envValue := any(nil)
	if opts.Env != nil {
		envValue = opts.Env
	}
	f.calls = append(f.calls, pyjson.NewObjectFrom(
		pyjson.F("run", items), pyjson.F("timeout", timeout), pyjson.F("env", envValue)))
	key := strings.Join(argv, " ")
	if f.runRaise[key] {
		return nil, errors.New("FileNotFoundError: 2")
	}
	row := f.runs[key]
	return &packaging.RunResult{Code: row.code, Stdout: row.stdout, Stderr: row.stderr}, nil
}

type fakeClientClock struct{ f *fake }

func (c fakeClientClock) NowStamp() string { return c.f.stamp }

func (f *fake) clientDeps() packaging.ClientDeps {
	return packaging.ClientDeps{
		FS:         f,
		Shutil:     f.whichPath,
		Run:        f.run,
		EnvironAll: func() map[string]string { return f.env },
		Executable: func() string { return f.executable },
		ModuleFile: func() string { return f.moduleFile },
		Cwd:        func() string { return f.cwd },
		Clock:      fakeClientClock{f: f},
		Version:    func() string { return f.version },
		Platform:   func() (string, string) { return f.system, f.machineName },
		OSName:     func() string { return f.osname },
		ZipBundle: func(src string, dst string) (string, error) {
			f.rec("zip_bundle", src, dst)
			return dst, nil
		},
		GateEnv: func(string) string { return "1" },
	}
}

// resolveFakePath 复刻假 `Path.resolve()` 的词法那一半（消 `.` / `..`；相对路径接到 cwd）。
func resolveFakePath(path string, cwd string) string {
	if path == "" {
		return "."
	}
	text := path
	if !strings.HasPrefix(text, "/") {
		base := strings.TrimRight(cwd, "/")
		if text == "." {
			text = base
		} else {
			text = base + "/" + text
		}
	}
	stack := []string{}
	for _, part := range strings.Split(text, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		stack = append(stack, part)
	}
	return "/" + strings.Join(stack, "/")
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────

func runClientshellCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	f := newFake(c)
	result, err := dispatchClientshell(t, f, c)
	if err != nil {
		// 异常分支**只冻类名**（掩码成 `<EXC>`），但 `calls` 照样要交出来 ——
		// 它才是"这条路上到底碰了机器哪几下"的证据。
		result = pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	calls := make([]any, 0, len(f.calls))
	for _, item := range f.calls {
		calls = append(calls, item)
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", calls))
}

func dispatchClientshell(t *testing.T, f *fake, c *pyjson.Object) (any, error) {
	t.Helper()
	fn := golden.Str(c, "fn")
	switch fn {
	case "cl_ui_url":
		return clientshell.UIURL(golden.Str(c, "base"), golden.Str(c, "token")), nil
	case "cl_session_to_dict":
		session := clientshell.NewSession(golden.Str(c, "base"), golden.Str(c, "token"))
		session.Window = strOr(golden.Str(c, "window"), "none")
		session.Tray = golden.Bool(c, "tray")
		session.Hints = golden.StrList(c, "hints")
		session.Update = golden.Value(c, "update")
		return session.ToDict(), nil
	case "cl_preflight_hints":
		return clientshell.PreflightHints(golden.Value(c, "caps")), nil
	case "cl_open_ui":
		shell := f.shell(c, false)
		session := clientshell.NewSession(golden.Str(c, "base"), golden.Str(c, "token"))
		backend := shell.OpenUI(session, strOr(golden.Str(c, "title"), clientshell.WindowTitle))
		return pyjson.NewObjectFrom(pyjson.F("backend", backend),
			pyjson.F("window", session.Window), pyjson.F("said", f.said)), nil
	case "cl_run":
		shell := f.shell(c, false)
		session, err := shell.Run(runOptions(c))
		if err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(pyjson.F("session", session.ToDict()),
			pyjson.F("said", f.said)), nil
	case "cl_run_windowed":
		shell := f.shell(c, true)
		session, err := shell.Run(runOptions(c))
		if err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(pyjson.F("session", session.ToDict()),
			pyjson.F("said", f.said)), nil
	case "cl_open_ui_real":
		shell := f.shell(c, true)
		session := clientshell.NewSession(golden.Str(c, "base"), golden.Str(c, "token"))
		backend := shell.OpenUI(session, strOr(golden.Str(c, "title"), clientshell.WindowTitle))
		return pyjson.NewObjectFrom(pyjson.F("backend", backend),
			pyjson.F("window", session.Window), pyjson.F("said", f.said)), nil
	case "cl_open_window_direct":
		deps := f.deps()
		base := golden.Str(c, "base")
		request := clientshell.WindowOpenRequest{
			URL:     clientshell.UIURL(base, golden.Str(c, "token")),
			Title:   strOr(golden.Str(c, "title"), clientshell.WindowTitle),
			LogHint: golden.Str(c, "log_hint"),
		}
		if base != "" {
			request.Ready = func() bool {
				return deps.EngineHealthOK(base, clientshell.ReadyTimeoutS)
			}
		}
		backend, err := deps.OpenWindow(request, floatOr(c, "timeout_s", clientshell.SplashTimeoutS),
			floatOr(c, "min_show_s", clientshell.SplashMinShowS))
		if err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(pyjson.F("backend", backend)), nil
	case "cl_force_foreground":
		deps := f.deps()
		deps.ForceForeground(&fakeWindow{f: f})
		return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil
	case "cl_engine_health_ok":
		deps := f.deps()
		return deps.EngineHealthOK(golden.Str(c, "base"),
			floatOr(c, "timeout", clientshell.ReadyTimeoutS)), nil
	case "cl_update_notice":
		shell := f.shell(c, false)
		update := shell.UpdateNotice(golden.Bool(c, "background"),
			floatOr(c, "timeout", clientshell.UpdateNoticeTimeoutS))
		return pyjson.NewObjectFrom(pyjson.F("update", update),
			pyjson.F("said", f.said)), nil
	case "cl_load_config":
		shell := f.shell(c, false)
		return pyjson.NewObjectFrom(pyjson.F("config", shell.Config()),
			pyjson.F("said", f.said)), nil
	case "cp_tree_assets":
		return f.clientDeps().TreeAssets(golden.Str(c, "src"))
	case "cp_hidden_imports":
		return packaging.HiddenImports(golden.Bool(c, "client")), nil
	case "cp_render_spec":
		return f.clientDeps().RenderSpec(packaging.RenderSpecOptions{
			SrcDir:  golden.Str(c, "src"),
			Name:    golden.Str(c, "name"),
			Client:  boolOr(c, "client", true),
			Console: boolOr(c, "console", true),
			Icon:    golden.Str(c, "icon"),
		})
	case "cp_find_pyinstaller":
		found, ok := f.clientDeps().FindPyInstaller(golden.Str(c, "python_exe"))
		if !ok {
			// **装箱坑**：`[]string(nil)` 装进 `any` 之后序列化成 `[]`，不是参考实现的 `None`。
			return any(nil), nil
		}
		return found, nil
	case "cp_default_icon":
		return f.clientDeps().DefaultIcon(golden.Str(c, "name")), nil
	case "cp_find_exe":
		path, _ := f.clientDeps().FindExe(golden.Str(c, "dist"), golden.Str(c, "name"))
		return path, nil
	case "cp_tree_stats":
		count, size := f.clientDeps().TreeStats(golden.Str(c, "root"))
		return pyjson.NewObjectFrom(pyjson.F("count", count), pyjson.F("size", size)), nil
	case "cp_platform_key":
		return f.clientDeps().PlatformKey(), nil
	case "cp_artifact_matrix":
		return artifactMatrix(t, f, c)
	case "cp_templates_ok":
		return packaging.TemplatesOK(golden.Str(c, "output")), nil
	case "cp_first_url":
		return packaging.FirstURL(golden.Str(c, "text")), nil
	case "cp_zip_client":
		target, err := f.clientDeps().ZipClient(packaging.ZipClientOptions{
			OutDir:   golden.Str(c, "out"),
			ZipPath:  golden.Str(c, "zip_path"),
			Version:  f.version,
			Platform: f.clientDeps().PlatformKey(),
		})
		if err != nil {
			return nil, err
		}
		return target, nil
	case "cp_smoke_test":
		rows := f.clientDeps().SmokeTest(golden.Str(c, "exe"),
			intOr(c, "timeout", 600), false, "")
		out := make([]any, 0, len(rows))
		for _, row := range rows {
			out = append(out, pyjson.NewObjectFrom(pyjson.F("cmd", row.Cmd),
				pyjson.F("passed", row.Passed), pyjson.F("output", row.Output)))
		}
		return out, nil
	case "cp_build_result_to_dict":
		result := &packaging.ClientBuildResult{
			OutDir:    golden.Str(c, "out"),
			Exe:       golden.Str(c, "exe"),
			Platform:  golden.Str(c, "platform"),
			Version:   golden.Str(c, "version"),
			FileCount: intOr(c, "file_count", 0),
			SizeBytes: int64(intOr(c, "size_bytes", 0)),
			DataFiles: intOr(c, "data_files", 0),
			Smoke:     smokeOf(c),
		}
		return result.ToDict(fakeClientClock{f: f}), nil
	case "cp_build_client":
		result, err := f.clientDeps().BuildClient(packaging.ClientBuildOptions{
			OutDir:    golden.Str(c, "out"),
			SrcDir:    golden.Str(c, "src"),
			Name:      golden.Str(c, "name"),
			Client:    boolOr(c, "client", true),
			Console:   boolOr(c, "console", true),
			Clean:     boolOr(c, "clean", true),
			Smoke:     boolOr(c, "smoke", true),
			Timeout:   intOr(c, "timeout", 1800),
			PythonExe: golden.Str(c, "python_exe"),
			Icon:      golden.Str(c, "icon"),
		})
		if err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(pyjson.F("result", result.ToDict(fakeClientClock{f: f})),
			pyjson.F("files", sortedKeysOf(f.files))), nil
	case "constants":
		return constantsClientshell(), nil
	}
	t.Fatalf("未知 fn：%s", fn)
	return nil, nil
}

// artifactMatrix 是**产物命名矩阵**那一组：命名 / 落点 / 老键别名读取侧仍认。
func artifactMatrix(t *testing.T, f *fake, c *pyjson.Object) (any, error) {
	t.Helper()
	version := strOr(golden.Str(c, "version"), "0.56.55")
	name := func(kind, ver, platform string) string {
		value, err := artifacts.ArtifactName(kind, ver, platform, "")
		if err != nil {
			t.Fatalf("ArtifactName(%s)：%v", kind, err)
		}
		return value
	}
	pathOf := func(root string) string {
		value, err := packaging.ClientZipTarget(version, "linux-x86_64", root)
		if err != nil {
			t.Fatalf("ClientZipTarget(%s)：%v", root, err)
		}
		return value
	}
	return pyjson.NewObjectFrom(
		pyjson.F("client_win", name("client", version, "windows-x86_64")),
		pyjson.F("client_mac_old_key", name("client", "v"+version, "darwin-arm64")),
		pyjson.F("setup_win_arm", name("setup", version, "windows-aarch64")),
		pyjson.F("engine_flat", name("engine", version, "")),
		pyjson.F("path_client", pathOf("/proj")),
		pyjson.F("path_idempotent", pathOf("/proj/dist/artifacts")),
		pyjson.F("build_dir_client", packaging.ClientBuildDir("windows-x86_64", "/proj")),
		pyjson.F("normalize_darwin", artifacts.NormalizePlatform("darwin-x86_64")),
		pyjson.F("normalize_aarch64", artifacts.NormalizePlatform("linux-aarch64")),
		pyjson.F("normalize_macos_aarch64", artifacts.NormalizePlatform("macos-aarch64")),
		pyjson.F("candidates_arm", artifacts.PlatformCandidates("linux-arm64")),
		pyjson.F("candidates_mac", artifacts.PlatformCandidates("macos-x86_64")),
		pyjson.F("cp_platform_key", f.clientDeps().PlatformKey()),
	), nil
}

// constantsClientshell 走**生产的那两份**常量表（测试不许自己造一张表 ——
// 那样测的是"测试自己的表"，生产改错了也照样绿）。
func constantsClientshell() *pyjson.Object {
	kinds := make([]any, 0, len(artifacts.Kinds))
	for _, item := range artifacts.Kinds {
		kinds = append(kinds, item)
	}
	aliases := map[string]any{}
	for key, value := range artifacts.PlatformAliases {
		aliases[key] = value
	}
	return pyjson.NewObjectFrom(
		pyjson.F("WINDOW_TITLE", clientshell.WindowTitle),
		pyjson.F("TRAY_ICON_NAME", clientshell.TrayIconName),
		pyjson.F("SPLASH_HTML", clientshell.SplashHTML),
		pyjson.F("SPEC_NAME", packaging.ClientSpecName),
		pyjson.F("MANIFEST_NAME", packaging.ClientManifestName),
		pyjson.F("MANIFEST_SCHEMA", packaging.ClientManifestSchema),
		pyjson.F("DEFAULT_NAME", packaging.ClientDefaultName),
		pyjson.F("ASSET_ROOTS", stringsToAny(packaging.ClientAssetRoots)),
		pyjson.F("HIDDEN_IMPORTS", stringsToAny(packaging.ClientHiddenImports)),
		pyjson.F("PLATFORM_ALIASES", aliases),
		pyjson.F("ARTIFACTS_DIR", artifacts.ArtifactsDir),
		pyjson.F("BUILD_DIR", artifacts.BuildDir),
		pyjson.F("PRODUCT", artifacts.Product),
		pyjson.F("KINDS", kinds),
	)
}

func stringsToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func sortedKeysOf(table map[string]string) []string {
	out := make([]string, 0, len(table))
	for key := range table {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// ── `Shell` 的构造（与 regen 的 `_make_shell` 一一对应）──────────────────────

func (f *fake) shell(c *pyjson.Object, realOpener bool) *clientshell.Shell {
	f.said = nil
	opts := clientshell.ShellOptions{
		Config:      f.config,
		ConfigGiven: boolOr(c, "config_given", true),
		Say:         func(message string) { f.said = append(f.said, message) },
	}
	if !realOpener {
		opts.WindowOpener = f.windowOpener(c)
	}
	// `Run` 的窗口优先那条分支只在"没有自定义 opener"时走 —— 与参考实现的
	// `self._window_opener is None` 是同一个判据（`WindowOpener == nil`）。
	return clientshell.NewShell(f.deps(), opts)
}

func (f *fake) windowOpener(c *pyjson.Object) clientshell.WindowOpener {
	mode := f.windowMode
	return func(request clientshell.WindowOpenRequest) (string, error) {
		f.rec("window_open", request.URL, request.Title, request.Ready != nil, request.LogHint)
		switch mode {
		case "raise":
			return "", errors.New("RuntimeError: 建窗失败")
		case "empty":
			return "", nil
		}
		return clientshell.WindowNative, nil
	}
}

func runOptions(c *pyjson.Object) clientshell.RunOptions {
	run := golden.Obj(golden.Value(c, "run"))
	return clientshell.RunOptions{
		Window:      golden.Bool(run, "window"),
		Tray:        golden.Bool(run, "tray"),
		Block:       golden.Bool(run, "block"),
		StopOnExit:  golden.Bool(run, "stop_on_exit"),
		URLOnly:     golden.Bool(run, "url_only"),
		CheckUpdate: golden.Bool(run, "check_update"),
		Title:       strOr(golden.Str(run, "title"), clientshell.WindowTitle),
	}
}

func smokeOf(c *pyjson.Object) []packaging.SmokeCheck {
	out := []packaging.SmokeCheck{}
	for _, raw := range golden.Arr(c, "smoke") {
		row, ok := raw.([]any)
		if !ok || len(row) < 3 {
			continue
		}
		cmd, _ := row[0].(string)
		passed, _ := row[1].(bool)
		output, _ := row[2].(string)
		out = append(out, packaging.SmokeCheck{Cmd: cmd, Passed: passed, Output: output})
	}
	return out
}

// ── 取值助手 ────────────────────────────────────────────────────────────────

func strOr(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func boolOr(c *pyjson.Object, key string, fallback bool) bool {
	if !golden.Has(c, key) {
		return fallback
	}
	return golden.Bool(c, key)
}

func intOr(c *pyjson.Object, key string, fallback int) int {
	if !golden.Has(c, key) {
		return fallback
	}
	return int(golden.Int(c, key))
}

// floatOr 取浮点字段（`golden.Int` 会把 0.5 截成 0，所以这一档要单独走）。
func floatOr(c *pyjson.Object, key string, fallback float64) float64 {
	if !golden.Has(c, key) {
		return fallback
	}
	switch value := golden.Value(c, key).(type) {
	case json.Number:
		number, err := value.Float64()
		if err != nil {
			return fallback
		}
		return number
	case float64:
		return value
	case int:
		return float64(value)
	case int64:
		return float64(value)
	}
	return fallback
}

func asString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// objToMap 把保序对象换成 `map[string]any`（值原样保留：字符串 / `json.Number` /
// 嵌套 `*pyjson.Object` 都行 —— `pyValue` 三种形状都认）。
func objToMap(obj *pyjson.Object) map[string]any {
	out := map[string]any{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

// addDirChain 复刻假件口径：声明一个目录 = 连它的父链一起当成"存在"
// （`Path.mkdir(parents=True)` 就是这个语义）。
func addDirChain(dirs map[string]bool, path string) {
	current := path
	for {
		dirs[current] = true
		parent := fakeParent(current)
		if parent == current || parent == "." || parent == "/" {
			dirs[parent] = true
			break
		}
		current = parent
	}
}

func fakeParent(path string) string {
	trimmed := strings.TrimRight(path, "/")
	index := strings.LastIndex(trimmed, "/")
	if index < 0 {
		return "."
	}
	if index == 0 {
		return "/"
	}
	return trimmed[:index]
}

// newFake 按用例声明装一台假机器（与 regen.py 的 `injected()` 一一对应）。
func newFake(c *pyjson.Object) *fake {
	f := &fake{
		files: map[string]string{}, dirs: map[string]bool{}, glob: map[string][]string{},
		statFail: map[string]bool{}, runs: map[string]fakeRunResult{},
		runRaise: map[string]bool{}, which: map[string]string{}, access: map[string]bool{},
		env: map[string]string{}, osname: "posix", cwd: "/proj", home: clientshellGoldenHome,
		executable: "/usr/bin/python3", system: "Linux", machineName: "x86_64",
		moduleFile: "/repo/src/deployfix/client_packaging.py", version: "9.9.9",
		stamp: "2026-09-20T12:00:00Z", webviewPresent: true, windowMode: "native",
		browserOK: true, trayMode: "ok", updateMode: "none",
	}
	fs := golden.Obj(golden.Value(c, "fs"))
	if fs != nil {
		if files := golden.Obj(golden.Value(fs, "files")); files != nil {
			for _, field := range files.Fields() {
				f.files[field.Key] = asString(field.Value)
			}
		}
		for _, item := range golden.StrList(fs, "dirs") {
			addDirChain(f.dirs, item)
		}
		for _, raw := range golden.Arr(fs, "glob") {
			row, _ := raw.([]any)
			if len(row) < 3 {
				continue
			}
			paths := []string{}
			if list, ok := row[2].([]any); ok {
				for _, item := range list {
					paths = append(paths, asString(item))
				}
			}
			f.glob[asString(row[0])+"\x00"+asString(row[1])] = paths
		}
		for _, item := range golden.StrList(fs, "stat_fail") {
			f.statFail[item] = true
		}
	}
	if runs := golden.Obj(golden.Value(c, "runs")); runs != nil {
		for _, field := range runs.Fields() {
			row := golden.Obj(field.Value)
			f.runs[field.Key] = fakeRunResult{
				code:   int(golden.Int(row, "rc")),
				stdout: golden.Str(row, "stdout"),
				stderr: golden.Str(row, "stderr"),
			}
		}
	}
	for _, item := range golden.StrList(c, "run_raise") {
		f.runRaise[item] = true
	}
	if which := golden.Obj(golden.Value(c, "which")); which != nil {
		for _, field := range which.Fields() {
			f.which[field.Key] = asString(field.Value)
		}
	}
	for _, item := range golden.StrList(c, "access") {
		f.access[item] = true
	}
	if environ := golden.Obj(golden.Value(c, "env")); environ != nil {
		for _, field := range environ.Fields() {
			f.env[field.Key] = asString(field.Value)
		}
	}
	if golden.Has(c, "now") {
		f.now = floatOr(c, "now", 0)
	}
	if stamp := golden.Str(c, "stamp"); stamp != "" {
		f.stamp = stamp
	}
	if machine := golden.Obj(golden.Value(c, "machine")); machine != nil {
		f.osname = strOr(golden.Str(machine, "osname"), "posix")
		f.nativeWindows = golden.Bool(machine, "native_windows")
		f.cwd = strOr(golden.Str(machine, "cwd"), "/proj")
		f.home = strOr(golden.Str(machine, "home"), clientshellGoldenHome)
		f.executable = strOr(golden.Str(machine, "executable"), "/usr/bin/python3")
		f.system = strOr(golden.Str(machine, "system"), "Linux")
		f.machineName = strOr(golden.Str(machine, "machine_name"), "x86_64")
		f.moduleFile = strOr(golden.Str(machine, "module_file"),
			"/repo/src/deployfix/client_packaging.py")
		f.version = strOr(golden.Str(machine, "version"), "9.9.9")
		f.hwnd = int(golden.Int(machine, "hwnd"))
	}
	if health := golden.Obj(golden.Value(c, "health")); health != nil {
		f.healthBody = golden.Str(health, "body")
		f.healthRaise = golden.Bool(health, "raise")
		if golden.Has(health, "status") {
			f.healthSeq = []int{int(golden.Int(health, "status"))}
		}
		seq := []int{}
		for _, raw := range golden.Arr(health, "seq") {
			switch value := raw.(type) {
			case json.Number:
				if number, err := value.Int64(); err == nil {
					seq = append(seq, int(number))
				}
			case float64:
				seq = append(seq, int(value))
			case int:
				seq = append(seq, value)
			}
		}
		if len(seq) > 0 {
			f.healthSeq = seq
		}
	}
	if webview := golden.Obj(golden.Value(c, "webview")); webview != nil {
		f.webviewPresent = boolOr(webview, "present", true)
		f.webviewCreateRaises = golden.Bool(webview, "create_raises")
	}
	f.windowMode = strOr(golden.Str(c, "window_mode"), "native")
	f.browserOK = boolOr(c, "browser_ok", true)
	f.browserRaise = golden.Bool(c, "browser_raise")
	f.trayMode = strOr(golden.Str(c, "tray_mode"), "ok")
	f.updateMode = strOr(golden.Str(c, "update_mode"), "none")
	f.updatePayload = golden.Obj(golden.Value(c, "update_payload"))
	if engine := golden.Obj(golden.Value(c, "engine")); engine != nil {
		f.engineBase = golden.Str(engine, "base_url")
		f.engineToken = golden.Str(engine, "token")
		f.engineLogPath = golden.Str(engine, "log_path")
		f.engineRaise = golden.Str(engine, "raise")
	}
	f.config = objToMap(golden.Obj(golden.Value(c, "config")))
	f.configErr = golden.Str(c, "load_config_mode") == "error"
	f.caps = objToMap(golden.Obj(golden.Value(c, "caps")))
	return f
}
