package clientshell_test

// 第 ⓪ 档（内嵌 WebView2 原生窗口）的**降级链判据**。
//
// 为什么这些判据能在 **Linux CI** 上跑：这一档的注入面是 `ShellOptions.NativeWindow`
// （`func(request) (nativewindow.Window, error)`），单测给假件就行 —— 于是
// "试原生档失败 ⇒ 落回 Edge 档" 与 "没装这一档 ⇒ 一个调用都不多做" 两条都能判
// （`DECISIONS` D45 约束 4：GUI 若只能人眼看 = 没有判据）。

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/nativewindow"
)

// fakeNativeWindow 记下"被 Navigate 到哪"，用来判"窗口真的指到加载页/界面地址上了"。
type fakeNativeWindow struct {
	navigated []string
	title     string
	closed    int
	waited    int
	hwnd      uintptr
	backend   string
	// v0.56.64（用户第 4 条）：换内容 / 关窗钩子各记一份。
	html      []string
	closeHook func() bool
}

func (w *fakeNativeWindow) Navigate(url string)   { w.navigated = append(w.navigated, url) }
func (w *fakeNativeWindow) SetTitle(title string) { w.title = title }
func (w *fakeNativeWindow) Close()                { w.closed++ }
func (w *fakeNativeWindow) Wait()                 { w.waited++ }
func (w *fakeNativeWindow) HWND() uintptr         { return w.hwnd }
func (w *fakeNativeWindow) Backend() string       { return w.backend }

// v0.56.64（用户第 4 条）给这一档加的三格：这一域的判据只关心"开窗那一段"，
// 所以这一份假件把它们做成**诚实的**最小实现（换内容/装钩子都成功、显隐都成功）。
func (w *fakeNativeWindow) SetHTML(html string) bool {
	w.html = append(w.html, html)
	return true
}
func (w *fakeNativeWindow) OnClose(fn func() bool) bool {
	w.closeHook = fn
	return true
}
func (w *fakeNativeWindow) Hide() bool { return true }
func (w *fakeNativeWindow) Show() bool { return true }

// TestShellPrefersTheNativeWindowTier ①：装了第 ⓪ 档 ⇒ **先试它**，成功就不再落到 Edge 档。
//
// 判据三条：窗口被 Navigate 到**加载页地址**（不是界面地址）、会话词表回 `pywebview`
// （参考实现那三个词，不进真实后端名）、Edge 档**一次都没被调用**。
func TestShellPrefersTheNativeWindowTier(t *testing.T) {
	const wantTitle = "妙手 · DeployFix 部署 Agent"
	f := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
	host := &fakeSplash{url: "http://127.0.0.1:53111/", waitHits: true}
	native := &fakeNativeWindow{hwnd: 0x1234, backend: nativewindow.BackendName}
	edgeCalls := 0
	said := []string{}

	shell := clientshell.NewShell(f.deps(), clientshell.ShellOptions{
		Config: map[string]any{}, ConfigGiven: true,
		Splash: func(string) (clientshell.SplashHost, error) { return host, nil },
		NativeWindow: func(request clientshell.WindowOpenRequest) (nativewindow.Window, error) {
			if request.Title != wantTitle {
				t.Errorf("窗口请求里的标题不对：%q（want %q）", request.Title, wantTitle)
			}
			return native, nil
		},
		WindowOpener: func(clientshell.WindowOpenRequest) (string, error) {
			edgeCalls++ // 走到这里就是判据失败：第 ⓪ 档成功时不该再问 Edge
			return clientshell.WindowNative, nil
		},
		Say: func(message string) { said = append(said, message) },
	})

	session, err := shell.Run(clientshell.RunOptions{Window: true, Block: true, Title: wantTitle})
	if err != nil {
		t.Fatalf("Run 报错：%v", err)
	}
	if len(native.navigated) != 1 || native.navigated[0] != host.url {
		t.Fatalf("原生窗口没被指到加载页：%v（want %q）", native.navigated, host.url)
	}
	if edgeCalls != 0 {
		t.Errorf("第 ⓪ 档成功之后还去开了 Edge 档 %d 次", edgeCalls)
	}
	if session.Window != clientshell.WindowNative {
		t.Errorf("会话词表应当仍是参考实现那三个词（%q），实际 %q",
			clientshell.WindowNative, session.Window)
	}
	if shell.NativeWindow() != native {
		t.Error("壳没把原生窗口交给调用方 —— CLI 就没法 `Wait()` 留住窗口")
	}
	joined := strings.Join(said, "|")
	if !strings.Contains(joined, "内嵌窗口已打开") || !strings.Contains(joined, nativewindow.BackendName) {
		t.Errorf("没有如实登记「开的哪一档」：%q", joined)
	}
	if !strings.Contains(joined, "hwnd=0x1234") {
		t.Errorf("没有把 HWND 写进日志（排查「窗口到底是谁的」要用）：%q", joined)
	}
}

// TestShellFallsBackWhenTheNativeTierFails ②：第 ⓪ 档失败（缺运行时 / 平台没有）⇒
// **如实记一行**并落到 Edge 档 —— 绝不因为换壳把界面开不出来。
func TestShellFallsBackWhenTheNativeTierFails(t *testing.T) {
	for _, failure := range []error{nativewindow.ErrRuntimeMissing, nativewindow.ErrUnsupported,
		errors.New("建窗失败")} {
		t.Run(failure.Error(), func(t *testing.T) {
			f := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
				engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
			host := &fakeSplash{url: "http://127.0.0.1:53111/", waitHits: true}
			edgeURLs := []string{}
			said := []string{}
			shell := clientshell.NewShell(f.deps(), clientshell.ShellOptions{
				Config: map[string]any{}, ConfigGiven: true,
				Splash: func(string) (clientshell.SplashHost, error) { return host, nil },
				NativeWindow: func(clientshell.WindowOpenRequest) (nativewindow.Window, error) {
					return nil, failure
				},
				WindowOpener: func(request clientshell.WindowOpenRequest) (string, error) {
					edgeURLs = append(edgeURLs, request.URL)
					return clientshell.WindowNative, nil
				},
				Say: func(message string) { said = append(said, message) },
			})
			session, err := shell.Run(clientshell.RunOptions{Window: true, Block: true})
			if err != nil {
				t.Fatalf("Run 报错：%v", err)
			}
			if len(edgeURLs) != 1 || edgeURLs[0] != host.url {
				t.Fatalf("没有落到 Edge 档：%v", edgeURLs)
			}
			if session.Window != clientshell.WindowNative {
				t.Errorf("会话词表不对：%q", session.Window)
			}
			if shell.NativeWindow() != nil {
				t.Error("失败那一档不该留下「用过的窗口」（CLI 会白等一个 Wait）")
			}
			joined := strings.Join(said, "|")
			if !strings.Contains(joined, "改用下一档窗口宿主") {
				t.Errorf("没有如实说「这一档不可用、改用下一档」：%q", joined)
			}
		})
	}
}

// TestShellWithoutNativeTierDoesNothingExtra ③：**没装这一档 ⇒ 一次都不调用**
// （老形状/金标与单测的调用序列必须一字不差 —— 这是"空缝"纪律）。
func TestShellWithoutNativeTierDoesNothingExtra(t *testing.T) {
	f := &fake{osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef"}
	host := &fakeSplash{url: "http://127.0.0.1:53111/", waitHits: true}
	edgeURLs := []string{}
	shell := clientshell.NewShell(f.deps(), clientshell.ShellOptions{
		Config: map[string]any{}, ConfigGiven: true,
		Splash: func(string) (clientshell.SplashHost, error) { return host, nil },
		WindowOpener: func(request clientshell.WindowOpenRequest) (string, error) {
			edgeURLs = append(edgeURLs, request.URL)
			return clientshell.WindowNative, nil
		},
	})
	if _, err := shell.Run(clientshell.RunOptions{Window: true, Block: true}); err != nil {
		t.Fatalf("Run 报错：%v", err)
	}
	if len(edgeURLs) != 1 {
		t.Fatalf("没装第 ⓪ 档时的行为应当与接线前一致：Edge 档被调 %d 次", len(edgeURLs))
	}
	if shell.NativeWindow() != nil {
		t.Error("没装第 ⓪ 档却留下了窗口句柄")
	}
}
