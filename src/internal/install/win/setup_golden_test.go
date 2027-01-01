package win_test

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/install"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
)

func TestGoldenWinsetup(t *testing.T) {
	const wantCases = 29

	cases, expected, err := golden.Load("winsetup")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceWininstallHome(cases)
	allowed, err := golden.LoadAllowed("winsetup")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	if len(allowed) != 0 {
		t.Fatalf("本域不该有允许差异（差异逐条写在 regen.py 文件头）：%d 条", len(allowed))
	}
	bucket := golden.Obj(cval(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range carr(cases, "cases") {
		c := golden.Obj(raw)
		id := cstr(c, "id")
		want := golden.Obj(cval(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runWinsetupCase(t, c)
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenWininstall(wantCanon, 1600), shortenWininstall(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

type setupFake struct {
	winFake

	stdinTTY      bool
	stdoutPresent bool
	attachOK      bool
	gui           *pyjson.Object
	perform       *pyjson.Object
}

func newSetupFake(t *testing.T, c *pyjson.Object) *setupFake {
	t.Helper()
	f := &setupFake{
		winFake:       *newWinFake(t, c),
		stdoutPresent: true,
		attachOK:      true,
		gui:           pyjson.NewObject(),
		perform:       pyjson.NewObject(),
	}
	machine := golden.Obj(cval(c, "machine"))
	f.stdinTTY = cbool(machine, "stdin_tty")
	if chas(machine, "stdout_present") {
		f.stdoutPresent = cbool(machine, "stdout_present")
	}
	if chas(machine, "attach_ok") {
		f.attachOK = cbool(machine, "attach_ok")
	}
	if value := golden.Obj(cval(c, "gui")); value != nil {
		f.gui = value
	}
	if value := golden.Obj(cval(c, "perform")); value != nil {
		f.perform = value
	}
	return f
}

// entryDeps 在 `winFake.deps()`（那 23 条）之上接上入口面的六条。
func (f *setupFake) entryDeps() win.Deps {
	deps := f.winFake.deps()
	deps.ClientUninstall = f.clientUninstall
	deps.PerformInstall = f.performInstall
	deps.StdinIsTTY = func() bool { return f.stdinTTY }
	deps.StdoutPresent = func() bool { return f.stdoutPresent }
	deps.AttachConsole = f.attachConsole
	deps.GUIAvailable = f.guiAvailable
	deps.RunGUI = f.runGUI
	return deps
}

func (f *setupFake) clientUninstall(opts install.ClientUninstallOptions) (*pyjson.Object, error) {
	f.recN("client_uninstall", opts.Root, opts.Purge, "<callable>")
	if msg := cstr(f.client, "uninstall_error"); msg != "" {
		return nil, &winTypedError{name: "_FakeRuntimeError", msg: msg}
	}
	if value := golden.Obj(cval(f.client, "uninstall")); value != nil {
		return value, nil
	}
	return pyjson.NewObjectFrom(pyjson.F("removed", true)), nil
}

func (f *setupFake) performInstall(payload string, opts win.PerformInstallOptions) (*pyjson.Object, error) {
	f.recN("perform_install", payload, opts.Root, opts.Shortcut, opts.Docker, opts.DryRun)
	if msg := cstr(f.perform, "error"); msg != "" {
		return nil, &winTypedError{name: "_FakeRuntimeError", msg: msg}
	}
	if result := golden.Obj(cval(f.perform, "result")); result != nil {
		return result, nil
	}
	return pyjson.NewObjectFrom(pyjson.F("action", "install"), pyjson.F("ok", true)), nil
}

func (f *setupFake) guiAvailable() (bool, error) {
	f.rec1("gui_available", true)
	if msg := cstr(f.gui, "available_error"); msg != "" {
		return false, &winTypedError{name: "_FakeRuntimeError", msg: msg}
	}
	if !chas(f.gui, "available") {
		return true, nil
	}
	return cbool(f.gui, "available"), nil
}

func (f *setupFake) runGUI(payload string, opts win.GUIRunOptions) (*pyjson.Object, error) {
	defaults := any(opts.Defaults)
	if opts.Defaults == nil {
		defaults = pyjson.NewObject()
	}
	plan := any(opts.DockerPlan)
	if opts.DockerPlan == nil {
		plan = pyjson.NewObject()
	}
	f.recN("run_gui", payload, defaults, opts.DryRun, plan, "<callable>", opts.DiagPath)
	if msg := cstr(f.gui, "run_error"); msg != "" {
		return nil, &winTypedError{name: "_FakeRuntimeError", msg: msg}
	}
	if run := golden.Obj(cval(f.gui, "run")); run != nil {
		return run, nil
	}
	return pyjson.NewObjectFrom(pyjson.F("ok", true), pyjson.F("action", "install"),
		pyjson.F("gui", "")), nil
}

func (f *setupFake) attachConsole() bool {
	f.rec1("attach_console", true)
	return f.attachOK
}

func runWinsetupCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	f := newSetupFake(t, c)
	deps := f.entryDeps()
	var value any
	var err error
	switch fn := cstr(c, "fn"); fn {
	case "attach_parent_console":
		value = pyjson.NewObjectFrom(pyjson.F("ok", win.AttachParentConsole(deps)))

	case "main":
		var code int
		code, err = win.Run(deps, clist(c, "argv"),
			win.EntryOptions{Ask: f.ask, Say: f.say})
		value = code

	default:
		t.Fatalf("未知 fn：%s", fn)
	}
	if err != nil {
		value = pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	return pyjson.NewObjectFrom(pyjson.F("result", value), pyjson.F("calls", f.callsAny()))
}

func TestAttachParentConsoleShortCircuits(t *testing.T) {
	asked := 0
	posix := win.Deps{
		OSName:        func() string { return "posix" },
		StdoutPresent: func() bool { asked++; return false },
		AttachConsole: func() bool { asked++; return true },
	}
	if win.AttachParentConsole(posix) {
		t.Error("非 Windows 上必须原样回 false")
	}
	if asked != 0 {
		t.Errorf("非 Windows 上连 StdoutPresent 都不该问（`os.name != \"nt\"` 先短掉）：问了 %d 次", asked)
	}

	attached := 0
	windows := win.Deps{
		OSName:        func() string { return "nt" },
		StdoutPresent: func() bool { return true },
		AttachConsole: func() bool { attached++; return true },
	}
	if win.AttachParentConsole(windows) {
		t.Error("已经有输出通道时必须**不动它**（回 false）")
	}
	if attached != 0 {
		t.Errorf("已经有输出通道时不许接父控制台：接了 %d 次", attached)
	}

	missing := win.Deps{
		OSName:        func() string { return "nt" },
		StdoutPresent: func() bool { return false },
		AttachConsole: func() bool { return false },
	}
	if win.AttachParentConsole(missing) {
		t.Error("AttachConsole 失败时如实回 false")
	}
	ok := win.Deps{
		OSName:        func() string { return "nt" },
		StdoutPresent: func() bool { return false },
		AttachConsole: func() bool { return true },
	}
	if !win.AttachParentConsole(ok) {
		t.Error("窗口版 exe 从命令行调用时必须接回父控制台")
	}
}

func TestRunDoesNotSilentlyFallBackWhenGUIFails(t *testing.T) {
	const raw = `{
	  "id": "unit_gui_loud", "fn": "main",
	  "argv": ["--gui", "--root", "/opt/df"],
	  "machine": {"osname": "posix", "stdin_tty": false, "stdout_present": true,
	              "embed": "/app/meipass"},
	  "fs": {"glob": [["/app/meipass", "deployfix-client-*.zip",
	                   ["/app/meipass/deployfix-client-0.1.0.zip"]]],
	         "files": {"/app/meipass/deployfix-client-0.1.0.zip": "PAYLOAD"}},
	  "zips": {"/app/meipass/deployfix-client-0.1.0.zip": {"names": ["DeployFix/DeployFix.exe"]}},
	  "docker": {"plan": {"kind": "ready", "message": "已就绪", "blocked": false}},
	  "gui": {"run_error": "win_setup_gui 未迁移"}
	}`
	c, err := pyjson.DecodeObject([]byte(raw))
	if err != nil {
		t.Fatalf("造用例失败：%v", err)
	}
	f := newSetupFake(t, c)
	code, runErr := win.Run(f.entryDeps(), clist(c, "argv"),
		win.EntryOptions{Ask: f.ask, Say: f.say})
	if runErr == nil {
		t.Fatal("GUI 起不来时必须把错误交回调用方（不许吞）")
	}
	if code == 0 {
		t.Errorf("GUI 起不来时退出码不许是 0：%d", code)
	}
	if !chas(f.gui, "run_error") {
		t.Fatal("用例没接上 run_error（这条断言会变成假绿）")
	}
	called := map[string]bool{}
	for _, call := range f.calls {
		for _, field := range call.Fields() {
			called[field.Key] = true
		}
	}
	if called["perform_install"] {
		t.Error("GUI 起不来时**静默退到控制台**了（D28：未迁必须响亮，不许换成另一条路）")
	}
	if called["gui_available"] {
		t.Error("显式 --gui 时参考实现**跳过**可用性检查，这里不该问 gui_available")
	}
}

func TestSystemEntrySeamsAreLoud(t *testing.T) {
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "1" }})
	available, err := deps.GUIAvailable()
	if err == nil || !win.IsNotMigrated(err) {
		t.Errorf("GUIAvailable 必须回未迁移错误（`win_setup_gui` 没迁）：%v", err)
	}
	if available {
		t.Error("未迁移时不许回 true（那就是假装界面在）")
	}
	if _, err := deps.RunGUI("x", win.GUIRunOptions{}); err == nil || !win.IsNotMigrated(err) {
		t.Errorf("RunGUI 必须回未迁移错误：%v", err)
	}
	if deps.PerformInstall == nil {
		t.Fatal("PerformInstall 没接上")
	}
}

func TestRunForwardsToTheLowerLayers(t *testing.T) {
	file := filepath.Join(winPackageDir(t), "setup_main.go")
	parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatalf("解析 setup_main.go 失败：%v", err)
	}
	required := []string{
		"AttachParentConsole", // 父控制台
		"ParseArgs",           // 参数表
		"InteractiveWizard",   // 向导（真实现）
		"PayloadZip",          // 内嵌产物
		"WriteResult",         // 结果 JSON
		"RunGUI",              // 界面（缝）
		"PerformInstall",
		"ClientUninstall", // 卸载（父层薄转发）
		"UnregisterARP",   // ARP 清理
		"DockerPlan",
		"GUIAvailable",
	}
	seen := map[string]bool{}
	forbidden := map[string]bool{
		"SetRegistryValues": true, "DeleteRegistryKey": true, "ExtractZip": true,
		"ClientInstall": true, "ClientStatus": true, "Mkdtemp": true,
	}
	bad := []string{}
	record := func(name string) {
		for _, wanted := range required {
			if name == wanted {
				seen[wanted] = true
			}
		}
		if forbidden[name] {
			bad = append(bad, name)
		}
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch callee := call.Fun.(type) {
		case *ast.Ident:
			record(callee.Name)
		case *ast.SelectorExpr:
			record(callee.Sel.Name)
		}
		return true
	})
	missing := []string{}
	for _, name := range required {
		if !seen[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Errorf("Run 必须薄转发到这些落点，缺：%s", strings.Join(missing, "、"))
	}
	if len(bad) > 0 {
		t.Errorf("入口自己调了下层原语（该由被调的那一层去调）：%s", strings.Join(bad, "、"))
	}
}

// TestErrorNilIsNotMigrated 让上面几条断言的"错误"与"未迁移"分得清（判据不许互串）。
func TestErrorNilIsNotMigrated(t *testing.T) {
	if win.IsNotMigrated(nil) {
		t.Error("nil 不是未迁移")
	}
	if win.IsNotMigrated(errors.New("随便一个错")) {
		t.Error("ordinary error 不是未迁移")
	}
	if win.IsNotMigrated(win.ErrRegistryGateClosed) {
		t.Error("闸门错误不是未迁移（两种结论不许混）")
	}
}
