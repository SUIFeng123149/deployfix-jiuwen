package engine_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/compose"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/engine"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/reuse"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/verify"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺 `Spawn` 引擎永远起不来、缺 `PidAlive` 会把活着的引擎
// 判成死的（随后"幂等 start"就变成"每次新起一个"）、缺 `FS` 的写面等于 `engine.json` 静默不落盘、
// 缺 `PortFree` 会把占用端口当空闲 —— 全是假结论），所以这里既钉"全接上"，
// 也钉"少一个必须点名 panic"（§10.4 第 69 条）。

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		GateEnv: func(string) string { return "" },
	})
	checks := []struct {
		name  string
		value any
	}{
		{"FS", system.FS},
		{"Paths", system.Paths},
		{"Spawn", system.Spawn},
		{"PortFree", system.PortFree},
		{"PortDenied", system.PortDenied},
		{"PortRanges", system.PortRanges},
		{"HTTPGet", system.HTTPGet},
		{"PidAlive", system.PidAlive},
		{"Cmdline", system.Cmdline},
		{"Signals", system.Signals},
		{"TokenHex", system.TokenHex},
		{"Clock", system.Clock},
		{"Environ", system.Environ},
		{"Executable", system.Executable},
		{"Frozen", system.Frozen},
		{"AppDir", system.AppDir},
		{"BootstrapHome", system.BootstrapHome},
		{"EnsureHiddenConsole", system.EnsureHiddenConsole},
		{"Warn", system.Warn},
		{"CreateApp", system.CreateApp},
		{"RunApp", system.RunApp},
		{"Children", system.Children},
		{"GateEnv", system.GateEnv},
	}
	if len(checks) != engine.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), engine.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
	if system.Version != "0.56.55" {
		t.Errorf("生产装配没把 Version 传下去：%q（它会写进 engine.json）", system.Version)
	}
	// 结构体里的两个子原语也要逐字段非 nil（`*Paths` / `*Signals` / `*Clock` 非 nil 不够）。
	if system.Paths.Join == nil || system.Paths.JoinAll == nil || system.Paths.Parent == nil ||
		system.Paths.Name == nil || system.Paths.ExpandUser == nil {
		t.Error("Paths 的五个字段没接全（宿主路径词法只有 internal/hostpath 那一份）")
	}
	if system.Signals.Graceful == nil || system.Signals.Force == nil || system.Signals.Send == nil {
		t.Error("Signals 的三个字段没接全")
	}
	if system.Clock.NowISO == nil || system.Clock.Monotonic == nil || system.Clock.Sleep == nil {
		t.Error("Clock 的三个字段没接全")
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil** —— 所以这里必须在 `Deps` 上直接置 nil 再判，
// 不能走 `any` 中转（§10.4 第 69 条）。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		GateEnv: func(string) string { return "" },
	})
	drops := []struct {
		name string
		drop func(d *engine.Deps)
	}{
		{"FS", func(d *engine.Deps) { d.FS = nil }},
		{"Paths", func(d *engine.Deps) { d.Paths = nil }},
		{"Spawn", func(d *engine.Deps) { d.Spawn = nil }},
		{"PortFree", func(d *engine.Deps) { d.PortFree = nil }},
		{"PortDenied", func(d *engine.Deps) { d.PortDenied = nil }},
		{"PortRanges", func(d *engine.Deps) { d.PortRanges = nil }},
		{"HTTPGet", func(d *engine.Deps) { d.HTTPGet = nil }},
		{"PidAlive", func(d *engine.Deps) { d.PidAlive = nil }},
		{"Cmdline", func(d *engine.Deps) { d.Cmdline = nil }},
		{"Signals", func(d *engine.Deps) { d.Signals = nil }},
		{"TokenHex", func(d *engine.Deps) { d.TokenHex = nil }},
		{"Clock", func(d *engine.Deps) { d.Clock = nil }},
		{"Environ", func(d *engine.Deps) { d.Environ = nil }},
		{"Executable", func(d *engine.Deps) { d.Executable = nil }},
		{"Frozen", func(d *engine.Deps) { d.Frozen = nil }},
		{"AppDir", func(d *engine.Deps) { d.AppDir = nil }},
		{"BootstrapHome", func(d *engine.Deps) { d.BootstrapHome = nil }},
		{"EnsureHiddenConsole", func(d *engine.Deps) { d.EnsureHiddenConsole = nil }},
		{"Warn", func(d *engine.Deps) { d.Warn = nil }},
		{"CreateApp", func(d *engine.Deps) { d.CreateApp = nil }},
		{"RunApp", func(d *engine.Deps) { d.RunApp = nil }},
		{"Children", func(d *engine.Deps) { d.Children = nil }},
		{"GateEnv", func(d *engine.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != engine.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), engine.InjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

// TestGateConstantsAreByteIdentical 闸门常量**逐字节相同 / 不撞名**。
//
// 子进程那道挂**十三处**（intake / compose / reuse / envfingerprint / sandbox /
// tools ×3 / verify / k8senv / selfcheck / deps / **engine**）；
// 端口与写盘两道是**本层新增的同类命名**（`DEPLOYFIX_ENGINE_ALLOW_*`）：
// 参考实现这里的探测原语是 `socket.bind` + `httpx`（不是 `verify` 的 TCP connect），
// 写的是引擎目录（不是项目目录）—— 所以**不能**借用别人的闸门名（借了就是"开一道连带开另一道"）。
func TestGateConstantsAreByteIdentical(t *testing.T) {
	pairs := []struct {
		what string
		got  string
		want string
	}{
		{"subprocess vs verify", engine.EnvAllowSubprocess, verify.EnvAllowSubprocess},
		{"subprocess vs selfcheck", engine.EnvAllowSubprocess, selfcheck.EnvAllowSubprocess},
		{"subprocess vs k8senv", engine.EnvAllowSubprocess, k8senv.EnvAllowSubprocess},
		{"subprocess vs compose", engine.EnvAllowSubprocess, compose.EnvAllowSubprocess},
		{"subprocess vs intake", engine.EnvAllowSubprocess, intake.EnvAllowSubprocess},
		{"subprocess vs reuse", engine.EnvAllowSubprocess, reuse.EnvAllowSubprocess},
		{"subprocess vs envfp", engine.EnvAllowSubprocess, envfingerprint.EnvAllowSubprocess},
		{"subprocess vs sandbox", engine.EnvAllowSubprocess, sandbox.EnvAllowSubprocess},
		{"subprocess vs tools", engine.EnvAllowSubprocess, tools.EnvAllowSubprocess},
		{"subprocess vs deps", engine.EnvAllowSubprocess, deps.EnvAllowSubprocess},
	}
	for _, pair := range pairs {
		if pair.got != pair.want {
			t.Errorf("闸门名不一致（%s）：engine=%q 对方=%q", pair.what, pair.got, pair.want)
		}
	}
	pattern := regexp.MustCompile(`^DEPLOYFIX_[A-Z0-9_]+_ALLOW_[A-Z0-9_]+$`)
	for _, name := range []string{engine.EnvAllowSubprocess, engine.EnvAllowNetwork, engine.EnvAllowWrite} {
		if !pattern.MatchString(name) {
			t.Errorf("闸门名不在家族里：%q（应为 DEPLOYFIX_*_ALLOW_*）", name)
		}
	}
	// 与**既有每一道**都不同名（撞名 = 两道闸门联动，用户开一道连带开了另一道）。
	others := map[string]string{
		"verify网络":    verify.EnvAllowNetwork,
		"deps写":       deps.EnvAllowWrite,
		"selfcheck网络": selfcheck.EnvAllowNetwork,
		"selfcheck写":  selfcheck.EnvAllowWrite,
	}
	for what, name := range others {
		if engine.EnvAllowNetwork == name {
			t.Errorf("端口/连接闸门与 %s 撞名：%q", what, name)
		}
		if engine.EnvAllowWrite == name {
			t.Errorf("写盘闸门与 %s 撞名：%q", what, name)
		}
	}
	if engine.EnvAllowNetwork == engine.EnvAllowWrite {
		t.Error("端口/连接闸门与写盘闸门不能同名")
	}
	if engine.EnvAllowSubprocess == engine.EnvAllowNetwork ||
		engine.EnvAllowSubprocess == engine.EnvAllowWrite {
		t.Error("子进程闸门不能与新增的两道同名")
	}
}

// TestGateClosedNeverTouchesPrimitives 闸门关着时**一个进程都不起、一次连接都不发、
// 一个字节都不写盘**，而且措辞是"这一步没做"（点名环境变量）——
// **不是**参考实现里"引擎启动超时 / 端口被占用"那个形状。
//
// **判据是落痕哨兵**：把闸门判定从生产原语上摘掉，这条立刻红；而它红的时候
// **不会真的碰到机器**（哨兵在真起进程 / 真发连接 / 真写盘之前就 +1）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	engine.ResetSentinels()
	home := t.TempDir()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})

	// ① 子进程原语：如实回错 + 点名环境变量。
	handle, err := system.FS.OpenDevNull()
	if err != nil {
		t.Fatalf("OpenDevNull 不该被闸门挡住（它不写盘）：%v", err)
	}
	if _, err := system.Spawn([]string{"deployfix", "engine", "serve"}, nil, handle, handle,
		engine.SpawnOptions{StartNewSession: true, CloseFDs: true}); err == nil {
		t.Error("闸门关着时 Spawn 没有如实回错")
	} else if !strings.Contains(err.Error(), engine.EnvAllowSubprocess) {
		t.Errorf("子进程闸门关着的错误没有点名环境变量：%v", err)
	}
	_ = handle.Close()

	// ② 端口探测 / HTTP：不发起任何连接。
	if system.PortFree("127.0.0.1", 8988) {
		t.Error("闸门关着时 PortFree 竟然回了 true（会把已占端口当空闲）")
	}
	if _, err := system.HTTPGet("http://127.0.0.1:8988/api/v1/health", 1.0, false, nil); err == nil {
		t.Error("闸门关着时 HTTPGet 没有如实回错")
	} else if !strings.Contains(err.Error(), engine.EnvAllowNetwork) {
		t.Errorf("端口/连接闸门关着的错误没有点名环境变量：%v", err)
	}

	// ③ 写盘原语：一个字节都不写。
	target := filepath.Join(home, "engine", "engine.json")
	if err := system.FS.WriteText(target, "{}"); err == nil {
		t.Error("闸门关着时 FS.WriteText 没有如实回错")
	} else if !strings.Contains(err.Error(), engine.EnvAllowWrite) {
		t.Errorf("写闸门关着的错误没有点名环境变量：%v", err)
	}
	if err := system.FS.MkdirAll(filepath.Join(home, "engine")); err == nil {
		t.Error("闸门关着时 FS.MkdirAll 没有如实回错")
	}
	if _, err := system.FS.OpenAppend(filepath.Join(home, "engine", "engine.log"), 0o644); err == nil {
		t.Error("闸门关着时 FS.OpenAppend 没有如实回错")
	}
	if err := system.FS.WriteFileMode(target, "{}", 0o600); err == nil {
		t.Error("闸门关着时 FS.WriteFileMode 没有如实回错")
	}
	if _, statErr := os.Stat(filepath.Join(home, "engine")); statErr == nil {
		t.Error("写闸门关着却真的建了目录")
	}

	// ④ 整条 start：闸门关着时**零外部调用**，且措辞是"未执行（闸门未开：…=1）"，
	//    **不是**参考实现里"端口全被占用 / 引擎启动超时 / 引擎进程拉起失败"那个形状。
	_, startErr := system.Start(map[string]any{"home": home}, engine.StartOptions{})
	if startErr == nil {
		t.Fatal("闸门关着时 Start 不该成功")
	}
	message := startErr.Error()
	for _, env := range []string{engine.EnvAllowSubprocess, engine.EnvAllowNetwork,
		engine.EnvAllowWrite} {
		if !strings.Contains(message, env+"=1") {
			t.Errorf("闸门关着时的措辞没有逐条点名 %s：%v", env, message)
		}
	}
	if !strings.Contains(message, "未执行") {
		t.Errorf("闸门关着时没有说清「这一步没做」：%v", message)
	}
	for _, forbidden := range []string{"引擎启动超时", "引擎进程拉起失败", "全部被占用"} {
		if strings.Contains(message, forbidden) {
			t.Errorf("闸门关着时落进了「试过了但起不来」的形状（%q）：%v", forbidden, message)
		}
	}
	if _, statErr := os.Stat(target); statErr == nil {
		t.Error("闸门关着却落了 engine.json")
	}
	if _, statErr := os.Stat(filepath.Join(home, "engine")); statErr == nil {
		t.Error("闸门关着却建了 engine 目录（BootstrapHome 也没被拦住）")
	}

	// ⑤ status / serve 也不许碰机器。
	if info := system.Status(map[string]any{"home": home}); info != nil {
		t.Error("闸门关着时 status 竟然报了一个可用实例")
	}
	if err := system.Serve("127.0.0.1", 8988); err == nil {
		t.Error("闸门关着时 serve 竟然成功了")
	}

	if calls := engine.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
	if calls := engine.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却发了 %d 次连接（落痕哨兵）", calls)
	}
	if calls := engine.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
}

// TestGateClosedPickPortWalksTheRealBranch 闸门关着时**下层的端口选择**走的是
// "11 个候选全被占用"那条**真实分支**（不是"凭空成功"）：端口探测本身被闸门折成 false，
// 于是顺延到 8998 之后报错 —— 这正是"闸门挂在生产原语上"的可观测证据。
//
// 业务入口（`Start`）另有**进门第一步**的闸门判定（见上一条），所以这里直接打
// `PickPort`（参考实现里 `_pick_port` 就是那个层次）。
func TestGateClosedPickPortWalksTheRealBranch(t *testing.T) {
	engine.ResetSentinels()
	home := t.TempDir()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		GateEnv: func(string) string { return "" },
		AppDir:  func() string { return home },
	})
	port, err := system.PickPort("127.0.0.1", 0, map[string]any{"home": home})
	if err == nil {
		t.Fatalf("端口闸门关着时不该选出端口（选到了 %d）", port)
	}
	if !strings.Contains(err.Error(), "8988-8998 全部被占用") {
		t.Errorf("闸门关着时没有走「全被占用」那条真实分支：%v", err)
	}
	if calls := engine.NetworkCalls(); calls != 0 {
		t.Errorf("端口闸门关着却探了 %d 次（落痕哨兵）", calls)
	}
	if calls := engine.ExternalCalls(); calls != 0 {
		t.Errorf("子进程闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
	if calls := engine.WriteCalls(); calls != 0 {
		t.Errorf("写闸门关着却写了 %d 次盘（落痕哨兵）", calls)
	}
}

// TestGateOpenUsesPrimitives 闸门**开着**时走的是注入的真原语（证明闸门不是写死的）。
//
// 这里注入**自己的假原语**（真起引擎 / 真探端口会碰机器，验收纪律见 §10.4 第 55 条），
// 断言"原语被调到了" —— 与 `internal/deps` / `internal/verify` 的同名单测同一手法。
func TestGateOpenUsesPrimitives(t *testing.T) {
	openEnv := func(string) string { return "1" }
	if engine.GateClosedSubprocess(openEnv) || engine.GateClosedNetwork(openEnv) ||
		engine.GateClosedWrite(openEnv) {
		t.Fatal("闸门开着却仍报关着")
	}
	if !engine.GateClosedSubprocess(func(string) string { return "" }) {
		t.Fatal("闸门关着却没报关着")
	}
	if engine.GateNote(engine.EnvAllowNetwork) != "（未执行：闸门未开：DEPLOYFIX_ENGINE_ALLOW_NETWORK=1）" {
		t.Errorf("闸门措辞不对：%q", engine.GateNote(engine.EnvAllowNetwork))
	}
	engine.ResetSentinels()
	appRoot := t.TempDir()
	system := engine.System(engine.SystemOptions{
		Version: "0.56.55",
		GateEnv: openEnv,
		AppDir:  func() string { return appRoot },
	})
	home := t.TempDir()
	reached := map[string]bool{}
	// `BootstrapHome` 换成记录器：**生产实现会真去建数据目录**（`config.BootstrapHome`），
	// 单测里不该碰用户目录 —— 这正是"注入点"的用途（金标里它也是假件）。
	system.BootstrapHome = func() { reached["bootstrap"] = true }
	system.PortFree = func(host string, port int) bool { reached["port"] = true; return port != 8988 }
	system.HTTPGet = func(url string, timeout float64, trustEnv bool,
		headers map[string]string) (int, error) {
		reached["http"] = true
		return 200, nil
	}
	system.Spawn = func(cmd []string, env map[string]string, stdout engine.File, stderr engine.File,
		opts engine.SpawnOptions) (engine.Process, error) {
		reached["spawn"] = true
		return &fakeChild{fake: &engineFake{t: t, files: map[string]string{}, dirs: map[string]bool{},
			open: map[int]*engineHandle{}, env: map[string]string{}, http: map[string]int{},
			pids: map[int]bool{}, cmdline: map[int]string{}, ports: map[int]bool{},
			children: engine.NewChildren()}, pid: 4242, script: map[string]any{}}, nil
	}
	system.FS = &engineFake{t: t, files: map[string]string{}, dirs: map[string]bool{},
		open: map[int]*engineHandle{}, env: map[string]string{}, http: map[string]int{},
		pids: map[int]bool{}, cmdline: map[int]string{}, ports: map[int]bool{},
		children: engine.NewChildren()}
	info, err := system.Start(map[string]any{"home": home}, engine.StartOptions{})
	if err != nil {
		t.Fatalf("闸门开着时 Start 不该报错：%v", err)
	}
	if info == nil || info.Port != 8989 {
		t.Fatalf("闸门开着时端口顺延没生效：%+v", info)
	}
	for _, name := range []string{"port", "http", "spawn", "bootstrap"} {
		if !reached[name] {
			t.Errorf("闸门开着时原语 %s 没被走到", name)
		}
	}
	// 落痕哨兵只在**生产**原语里 +1：这里用的是假件，所以仍然恒 0。
	if calls := engine.ExternalCalls(); calls != 0 {
		t.Errorf("假件不该动生产哨兵：%d", calls)
	}
}

// TestEngineOwnsThePrimitives 这一层**必须自己持有**那几个机器原语（否则闸门挂不住）。
//
// 反向守卫：读源码，确认 `internal/engine` 里真的出现了 `os.MkdirAll` / `net.Listen`
// / `proc.Start` / `syscall.Kill`（平台文件）—— 防止有人把生产原语改成打桩。
func TestEngineOwnsThePrimitives(t *testing.T) {
	root := repoRootForEngine(t)
	expectations := map[string][]string{
		"system.go":           {"os.MkdirAll(", "net.Listen(", "proc.Start(", "http.NewRequest("},
		"platform_unix.go":    {"syscall.Kill(", "/proc/"},
		"platform_windows.go": {"winhost.KillPID(", "winhost.PidAlive("},
	}
	for name, needles := range expectations {
		data, err := os.ReadFile(filepath.Join(root, "internal", "engine", name))
		if err != nil {
			t.Errorf("读不到 %s：%v", name, err)
			continue
		}
		for _, needle := range needles {
			if !strings.Contains(string(data), needle) {
				t.Errorf("%s 里找不到 %q —— 生产原语是不是被改成打桩了？", name, needle)
			}
		}
	}
}

func repoRootForEngine(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd() // 测试在 internal/engine 里跑
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(dir, "..", ".."))
}
