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

// clientFactsForTest 是最小的机器事实（本轨这两条判据不读盘、不起进程）。
func clientFactsForTest() systemFacts {
	return systemFacts{
		Version: "9.9.9-test",
		Home:    "/tmp/df-client-test",
		Environ: func(string) string { return "" },
		Stderr:  io.Discard,
	}
}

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

func TestClientShellOptionsInstallWindowTier(t *testing.T) {
	shell := clientShellOptions(clientshell.ShellOptions{}, clientFactsForTest(), nil)
	if shell.WindowOpener == nil {
		t.Fatal("生产装配没装窗口档：`Run(window=True)` 会退回只打印地址那条路（界面开不出来）")
	}
}

func TestClientShellOptionsInstallSplashHost(t *testing.T) {
	shell := clientShellOptions(clientshell.ShellOptions{}, clientFactsForTest(), nil)
	if shell.WindowOpener == nil {
		t.Fatal("生产装配没装窗口档（前一条判据管的），加载页这条判据无从谈起")
	}
	if shell.Splash == nil {
		t.Fatal("生产装配没装加载页宿主：双击之后到界面出现这段等待是**黑屏**的")
	}
}

func TestClientShellOptionsInstallNativeWindowTier(t *testing.T) {
	shell := clientShellOptions(clientshell.ShellOptions{}, clientFactsForTest(), nil)
	if shell.NativeWindow == nil {
		t.Fatal("生产装配没装第 ⓪ 档（内嵌 WebView2 原生窗口）：换壳这一轮等于没生效")
	}
	window, err := shell.NativeWindow(clientshell.WindowOpenRequest{})
	if runtime.GOOS == "windows" {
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
	if exe, found := probes.WindowPath(); found {
		t.Errorf("假目录下不该找到 Edge（找到了 %q）", exe)
	}
	_, _ = clientWindowOpener(probes)(clientshell.WindowOpenRequest{URL: "http://127.0.0.1:8988/"})
	if !strings.Contains(logged.String(), "宿主第 1 档") {
		t.Errorf("降级没有日志（`GUI-PLAN` §7 的判据）：%q", logged.String())
	}
}
