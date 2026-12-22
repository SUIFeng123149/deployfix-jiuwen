package cli

import (
	"errors"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/nativewindow"
)

// 第十五批 · 客户端轨的两条**接线判据**（`package cli` 内部测试：这几格是未导出的）。
//
// 为什么单开一份内部测试而不是塞进 `run_client_update_install_test.go`（那份是
// `package cli_test`）：本轨的两条判据要看的是**生产装配自己**做了什么 ——
// ① `clientShellOptions` 有没有真的把窗口档装上；② 宿主三档折成壳的词表对不对。
// 两者都不该经"假件注入"那条路（那条路测的是命令体，不是装配）。

// clientFactsForTest 是最小的机器事实（本轨这两条判据不读盘、不起进程）。
func clientFactsForTest() systemFacts {
	return systemFacts{
		Version: "9.9.9-test",
		Home:    "/tmp/df-client-test",
		Environ: func(string) string { return "" },
		Stderr:  io.Discard,
	}
}

// TestClientShellRunIsWiredInProduction 生产装配真的装了 `ClientShellRun`。
//
// 反面就是本条要拦的那个形状：`cli.System()` 漏调 `systemClient` ⇒ 这一格是 nil ⇒
// `Deps.Require()` **点名**它（`ClientShellRun`），`client` 命令一个字节都跑不了
// （换台机器就是"双击了、界面没开"）。判据走**注入点清单**（包里唯一那一份），
// 不另抄一张名字表。
func TestClientShellRunIsWiredInProduction(t *testing.T) {
	home := t.TempDir()
	system := System(SystemOptions{
		Version:    "9.9.9-test",
		ProgName:   "cli_test",
		Home:       home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Environ:    func(string) string { return "" },
		Stdout:     io.Discard,
		Stderr:     io.Discard,
	})
	seen := false
	for _, point := range InjectionPoints() {
		if point.Name != "ClientShellRun" {
			continue
		}
		seen = true
		if point.Missing(system) {
			t.Errorf("生产装配漏了注入点 ClientShellRun（`system_wire.go` 里 `systemClient` 没被调到？）")
		}
	}
	if !seen {
		t.Fatal("注入点清单里没有 ClientShellRun（这条判据会假绿）")
	}
}

// TestClientShellOptionsInstallWindowTier 生产装配给命令体交上来的 `ShellOptions`
// 装上**窗口档**（第 ① 档 = Edge 应用模式窗口，`D45`）。
//
// 不装会怎样：`clientshell.Shell.Run(window=True)` 因为"Go 侧没有 webview 绑定"
// 退回 `run(window=False)` —— 第 ②/③ 档一次都走不到，用户看到"界面没开"。
func TestClientShellOptionsInstallWindowTier(t *testing.T) {
	shell := clientShellOptions(clientshell.ShellOptions{}, clientFactsForTest(), nil)
	if shell.WindowOpener == nil {
		t.Fatal("生产装配没装窗口档：`Run(window=True)` 会退回只打印地址那条路（界面开不出来）")
	}
}

// TestClientShellOptionsInstallSplashHost 生产装配给命令体交上来的 `ShellOptions`
// 装上**加载页宿主**（第十九条轨道；用户报的「双击启动应用的加载页面也没了」）。
//
// 不装会怎样：`Run(window=True)` 走"先起引擎、就绪了才开窗"的老路 —— 双击之后屏幕上
// 什么都没有，几秒后界面突然出现（加载页整条流程一次都走不到）。
func TestClientShellOptionsInstallSplashHost(t *testing.T) {
	shell := clientShellOptions(clientshell.ShellOptions{}, clientFactsForTest(), nil)
	if shell.WindowOpener == nil {
		t.Fatal("生产装配没装窗口档（前一条判据管的），加载页这条判据无从谈起")
	}
	if shell.Splash == nil {
		t.Fatal("生产装配没装加载页宿主：双击之后到界面出现这段等待是**黑屏**的")
	}
}

// TestClientShellOptionsInstallNativeWindowTier 生产装配还要装上**第 ⓪ 档**：
// 内嵌 WebView2 的原生窗口（用户 2026-09-24 拍板换壳 —— 要的是"任务栏、窗口图标、
// 默认尺寸与位置全部归我们"）。
//
// 不装会怎样：界面还是 Edge 应用模式那个窗口 —— 图标取自页面 favicon、
// `--window-size` 被吞掉、与用户的 Edge 共用 profile（正是换壳要摆脱的三件事）。
//
// 判据打在**装配**上（不是假件注入那条路）：这两格都是未导出的，只有 `package cli` 看得见。
func TestClientShellOptionsInstallNativeWindowTier(t *testing.T) {
	shell := clientShellOptions(clientshell.ShellOptions{}, clientFactsForTest(), nil)
	if shell.NativeWindow == nil {
		t.Fatal("生产装配没装第 ⓪ 档（内嵌 WebView2 原生窗口）：换壳这一轮等于没生效")
	}
	// 拿一个空标题的请求问它：**不是**要真起窗口（Linux 上必然回 ErrUnsupported），
	// 而是判"这一格接的是生产那一条"（接错的实现不会回这两个错误值）。
	window, err := shell.NativeWindow(clientshell.WindowOpenRequest{})
	if runtime.GOOS == "windows" {
		// Windows 上这一条会**真起一个窗口** ⇒ 只在真的跑得起来的机器上留痕，不在这里判：
		// 真机判据在 `_scratch/round_shell/`（`SHELL_WV2=PASS`）与 acceptance 的 Windows 那一趟。
		if window != nil {
			window.Close()
		}
		return
	}
	if !errors.Is(err, nativewindow.ErrUnsupported) {
		t.Errorf("非 Windows 上第 ⓪ 档必须稳定地回 ErrUnsupported（降级链的挂点），实际 %v", err)
	}
	if window != nil {
		t.Error("失败时不许回半成品窗口")
	}
}

// TestClientShellOptionsKeepCallerNativeTier 调用方自己给了第 ⓪ 档就**一个字都不动**
// （契约与 `window_opener=` 同义：单测/定制壳自己管窗口）。
func TestClientShellOptionsKeepCallerNativeTier(t *testing.T) {
	mine := func(clientshell.WindowOpenRequest) (nativewindow.Window, error) {
		return nil, nativewindow.ErrRuntimeMissing
	}
	shell := clientShellOptions(clientshell.ShellOptions{NativeWindow: mine}, clientFactsForTest(), nil)
	if shell.NativeWindow == nil {
		t.Fatal("调用方给的窗口档被丢掉了")
	}
	if _, err := shell.NativeWindow(clientshell.WindowOpenRequest{}); !errors.Is(err, nativewindow.ErrRuntimeMissing) {
		t.Errorf("装配把调用方给的那一条换掉了：%v", err)
	}
}

// TestClientAppWindowArgvCarriesTheSize 钉住第 ① 档窗口的 argv：`--app=` 由 `clientshell`
// 那一份给（不重造第二份形状），尺寸那一个开关由**本层**追加。
//
// 用户 2026-09-23 的原话：「应用打开的默认比例应该是 16:9」——1280×720 正好是 16:9，
// 而**真机实测**（`GetWindowRect` 量窗口）证明 Edge 应用模式窗口认这个开关。
func TestClientAppWindowArgvCarriesTheSize(t *testing.T) {
	argv := clientAppWindowArgv(`C:\edge\msedge.exe`, "http://127.0.0.1:8988/?token=t")
	if len(argv) != 3 {
		t.Fatalf("argv 形状不对：%q", argv)
	}
	if argv[0] != `C:\edge\msedge.exe` {
		t.Errorf("第 0 项不是宿主 exe：%q", argv[0])
	}
	if argv[1] != "--app=http://127.0.0.1:8988/?token=t" {
		t.Errorf("第 1 项不是 --app=<url>（`clientshell.EdgeAppArgv` 给的那一份）：%q", argv[1])
	}
	if argv[2] != clientshell.AppWindowSizeFlag() {
		t.Errorf("第 2 项不是尺寸开关：%q", argv[2])
	}
	if clientshell.AppWindowSizeFlag() != "--window-size=1280,720" {
		t.Errorf("尺寸开关的字面量变了（16:9 ⇒ 1280x720）：%q", clientshell.AppWindowSizeFlag())
	}
}

// TestClientShellOptionsKeepCallerSplash 调用方自己给的加载页宿主不许被覆盖（与
// `WindowOpener` 同一条契约：定制壳说了算）。
func TestClientShellOptionsKeepCallerSplash(t *testing.T) {
	called := false
	caller := func(string) (clientshell.SplashHost, error) {
		called = true
		return nil, errNoAppWindowHost
	}
	shell := clientShellOptions(clientshell.ShellOptions{Splash: caller},
		clientFactsForTest(), nil)
	if _, err := shell.Splash("妙手（DeployFix）"); !called {
		t.Fatalf("调用方给的 Splash 被覆盖了（err=%v）", err)
	}
}

// TestClientShellOptionsKeepCallerOpener 调用方（单测假件 / 定制壳）自己的
// `WindowOpener` **一个字都不动** —— 契约与参考实现的 `window_opener=` 逐字同义。
func TestClientShellOptionsKeepCallerOpener(t *testing.T) {
	called := false
	caller := func(clientshell.WindowOpenRequest) (string, error) {
		called = true
		return clientshell.WindowNone, nil
	}
	shell := clientShellOptions(clientshell.ShellOptions{WindowOpener: caller},
		clientFactsForTest(), nil)
	backend, err := shell.WindowOpener(clientshell.WindowOpenRequest{URL: "http://127.0.0.1:8988/"})
	if err != nil || backend != clientshell.WindowNone || !called {
		t.Fatalf("调用方给的 WindowOpener 被覆盖了：backend=%q err=%v called=%v", backend, err, called)
	}
}

// TestClientWindowBackendFollowsHostTiers 宿主三档 → 客户端壳词表的折算。
//
//	① `HostWindow` （Edge 应用窗口起来了）  → `pywebview`（**档位语义**：独立窗口宿主）
//	② `HostBrowser`（系统默认浏览器起来了）  → `browser`
//	③ `HostNone`   （都没有）                → 空串（交给 `OpenUI` 自己的第 ②/③ 档）
//
// ⚠ 第 ③ 档**必须**回空串而不是 `WindowNone`：回 `WindowNone` 会让 `OpenUI` 以为
// "已经处理完了"，"请手动打开：<地址>"那句就永远打不出来（用户连地址都看不到）。
func TestClientWindowBackendFollowsHostTiers(t *testing.T) {
	cases := []struct {
		name    string
		probes  clientshell.HostProbes
		want    string
		wantErr bool
	}{
		{
			name: "① Edge 在 ⇒ 第 1 档（独立窗口宿主）",
			probes: clientshell.HostProbes{
				WindowPath:       func() (string, bool) { return "/opt/edge/msedge.exe", true },
				WindowCandidates: func() []string { return []string{"/opt/edge/msedge.exe"} },
				StartWindow:      func(string, string) error { return nil },
			},
			want: clientshell.WindowNative,
		},
		{
			name: "② 没有 Edge、浏览器起来了 ⇒ 第 2 档",
			probes: clientshell.HostProbes{
				WindowPath:  func() (string, bool) { return "", false },
				OpenBrowser: func(string) (bool, error) { return true, nil },
			},
			want: clientshell.WindowBrowser,
		},
		{
			name: "③ 宿主都没有 ⇒ 回空串（OpenUI 接着打地址）",
			probes: clientshell.HostProbes{
				WindowPath:  func() (string, bool) { return "", false },
				OpenBrowser: func(string) (bool, error) { return false, nil },
			},
			want: "",
		},
	}
	for _, item := range cases {
		backend, err := clientWindowOpener(item.probes)(
			clientshell.WindowOpenRequest{URL: "http://127.0.0.1:8988/"})
		if (err != nil) != item.wantErr {
			t.Errorf("%s：err=%v（期望有错=%v）", item.name, err, item.wantErr)
		}
		if backend != item.want {
			t.Errorf("%s：窗口后端 %q（期望 %q）", item.name, backend, item.want)
		}
	}
}

// TestClientWindowBackendNoneIsNotWindowNone 把"第 ③ 档不许回 `WindowNone`"单独钉一条：
// 这两件事在**类型上**都是字符串，只有这条判据能把它们分开（`OpenUI` 的收场语义靠它）。
func TestClientWindowBackendNoneIsNotWindowNone(t *testing.T) {
	backend, _ := clientWindowBackend(clientshell.HostDecision{Tier: clientshell.HostNone})
	if backend == clientshell.WindowNone {
		t.Fatalf("第 ③ 档回了 `WindowNone`：`OpenUI` 会当成" +
			"「窗口已处理」而**不打**「请手动打开：<地址>」（用户连地址都看不到）")
	}
	if backend != "" {
		t.Fatalf("第 ③ 档要回空串（好让 `OpenUI` 走它自己的第 ②/③ 档），回了 %q", backend)
	}
}

// TestClientHostProbesUseTheSharedChain 生产探针接的是**同一份**宿主三档
// （`clientshell` 的纯函数 + `internal/proc` / `internal/shellenv` 两个全树唯一的原语），
// 不是另写一份找法。
//
// ⚠ **不许**在这里断言"本机找不找得到 Edge"：那是**环境**判据（Linux CI 没有、
// Windows 装机必有），换台机器就红（教训 220 那一族）。这里只钉形状：候选路径
// 必须来自 `clientshell.EdgeCandidates`，日志必须落到注入的流上。
func TestClientHostProbesUseTheSharedChain(t *testing.T) {
	facts := clientFactsForTest()
	facts.Environ = func(name string) string {
		if name == "ProgramFiles(x86)" {
			return "/opt/fake-programs-x86"
		}
		return ""
	}
	logged := &strings.Builder{}
	facts.Stderr = logged
	probes := systemClientHostProbes(facts, func(string) (bool, error) {
		return false, clientshell.ErrSubprocessGateClosed
	})
	if probes.WindowPath == nil || probes.WindowCandidates == nil || probes.StartWindow == nil ||
		probes.OpenBrowser == nil || probes.Logf == nil {
		t.Fatalf("生产探针有空格：%+v", probes)
	}
	candidates := probes.WindowCandidates()
	if len(candidates) == 0 {
		t.Fatal("候选路径表是空的（`clientshell.EdgeCandidates` 没被用上？这条判据会假绿）")
	}
	for _, candidate := range candidates {
		if !strings.Contains(candidate, "Microsoft") {
			t.Errorf("候选路径形状不对（应当来自 `clientshell.EdgeCandidates`）：%q", candidate)
		}
	}
	// 真实探一次（读的是上面那个假 `ProgramFiles(x86)` ⇒ 确定性地"没找到"）。
	if exe, found := probes.WindowPath(); found {
		t.Errorf("假目录下不该找到 Edge（找到了 %q）", exe)
	}
	// 走一遍宿主链：本机第 ① 档找不到 ⇒ `ChooseHost` 必须**响亮写日志**（降级要说明为什么）。
	_, _ = clientWindowOpener(probes)(clientshell.WindowOpenRequest{URL: "http://127.0.0.1:8988/"})
	if !strings.Contains(logged.String(), "宿主第 1 档") {
		t.Errorf("降级没有日志（`GUI-PLAN` §7 的判据）：%q", logged.String())
	}
}
