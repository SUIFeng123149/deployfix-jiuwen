package clientshell_test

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
	html      []string
	closeHook func() bool
}

func (w *fakeNativeWindow) Navigate(url string)   { w.navigated = append(w.navigated, url) }
func (w *fakeNativeWindow) SetTitle(title string) { w.title = title }
func (w *fakeNativeWindow) Close()                { w.closed++ }
func (w *fakeNativeWindow) Wait()                 { w.waited++ }
func (w *fakeNativeWindow) HWND() uintptr         { return w.hwnd }
func (w *fakeNativeWindow) Backend() string       { return w.backend }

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
			edgeCalls++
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
