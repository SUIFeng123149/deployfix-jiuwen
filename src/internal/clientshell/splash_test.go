package clientshell_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"deployfix/src/internal/clientshell"
)

// fakeSplash 是"加载页宿主"的假件：只记动作，不起监听。
type fakeSplash struct {
	url      string
	ready    []string
	failed   []string
	waits    []float64
	closed   int
	waitHits bool
}

func (h *fakeSplash) URL() string { return h.url }
func (h *fakeSplash) Ready(appURL string) {
	h.ready = append(h.ready, appURL)
}
func (h *fakeSplash) Failed(reason string)              { h.failed = append(h.failed, reason) }
func (h *fakeSplash) FailedAtPort(reason string, _ int) { h.Failed(reason) }
func (h *fakeSplash) Wait(timeout float64) bool {
	h.waits = append(h.waits, timeout)
	return h.waitHits
}
func (h *fakeSplash) Close() { h.closed++ }

func TestSplashPageKeepsTheFrozenHTML(t *testing.T) {
	page := clientshell.SplashPage()
	if !strings.HasPrefix(page, "<!DOCTYPE html>") {
		t.Errorf("加载页开头不对：%q", page[:20])
	}
	frozen := clientshell.SplashHTML
	headCut := strings.Index(frozen, "</head>")
	bodyCut := strings.Index(frozen, "</body>")
	if headCut < 0 || bodyCut < 0 {
		t.Fatal("SplashHTML 里没有 </head> 或 </body> —— 金标常量被改了？")
	}
	for _, piece := range []string{frozen[:headCut], frozen[headCut:bodyCut], frozen[bodyCut:]} {
		if !strings.Contains(page, piece) {
			t.Errorf("加载页与冻结的 SplashHTML 不一致（缺一段 %q…）", piece[:min(24, len(piece))])
		}
	}
	for _, needle := range []string{"fetch(\"/state\"", "location.replace(\"/go\")",
		"window.__df_fail", `rel="icon"`, "data:image/svg+xml",
		"window.resizeTo(1280, 720)"} {
		if !strings.Contains(page, needle) {
			t.Errorf("加载页里缺 %q", needle)
		}
	}
	// 16:9 的两个数只在 `clientshell` 写一次：开关与页面里的 `resizeTo` 必须同源。
	if got := clientshell.AppWindowSizeFlag(); got != "--window-size=1280,720" {
		t.Errorf("AppWindowSizeFlag() = %q（16:9 ⇒ --window-size=1280,720）", got)
	}
	if clientshell.AppWindowWidth*9 != clientshell.AppWindowHeight*16 {
		t.Errorf("默认尺寸不是 16:9：%dx%d", clientshell.AppWindowWidth, clientshell.AppWindowHeight)
	}
	// 图标必须在 </head> 之前、脚本在 </body> 之前（顺序反了浏览器就不认）。
	if strings.Index(page, `rel="icon"`) > strings.Index(page, "</head>") {
		t.Error("图标注入到 </head> 之后了")
	}
	if strings.LastIndex(page, "<script>") > strings.Index(page, "</body>") {
		t.Error("轮询脚本插到 </body> 之后了")
	}
}

func TestSystemSplashHostServesPageStateAndHandoff(t *testing.T) {
	clientshell.ResetSentinels()
	openGates := func(string) string { return "1" }
	host, err := clientshell.SystemSplashStarter(openGates)("妙手（DeployFix）")
	if err != nil {
		t.Fatalf("起加载页宿主失败：%v", err)
	}
	defer host.Close()
	if !strings.HasPrefix(host.URL(), "http://127.0.0.1:") {
		t.Fatalf("加载页地址只许是回环：%q", host.URL())
	}

	get := func(path string, follow bool) (*http.Response, string) {
		t.Helper()
		client := &http.Client{}
		if !follow {
			client.CheckRedirect = func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}
		}
		response, err := client.Get(strings.TrimSuffix(host.URL(), "/") + path)
		if err != nil {
			t.Fatalf("GET %s 失败：%v", path, err)
		}
		defer func() { _ = response.Body.Close() }()
		body, _ := io.ReadAll(response.Body)
		return response, string(body)
	}

	response, body := get("/", true)
	if response.StatusCode != 200 || !strings.Contains(body, "正在启动") {
		t.Errorf("加载页没出来：HTTP %d / %q", response.StatusCode, body[:min(len(body), 80)])
	}
	response, body = get("/state", true)
	if response.StatusCode != 200 || !strings.Contains(body, `"ready":false`) {
		t.Errorf("/state 没就绪那一档不对：%d %s", response.StatusCode, body)
	}
	if strings.Contains(body, "token") {
		t.Errorf("/state 里不许出现令牌：%s", body)
	}
	response, _ = get("/go", false)
	if response.StatusCode != http.StatusConflict {
		t.Errorf("没就绪时 /go 应当是 409，实际 %d", response.StatusCode)
	}
	appURL := "http://127.0.0.1:8988/?token=deadbeef"
	host.Ready(appURL)
	response, body = get("/state", true)
	if !strings.Contains(body, `"ready":true`) {
		t.Errorf("就绪之后 /state 还是 false：%s", body)
	}
	if strings.Contains(body, "deadbeef") {
		t.Errorf("就绪之后 /state 把令牌带出来了：%s", body)
	}
	response, body = get("/go", false)
	if response.StatusCode != http.StatusFound {
		t.Fatalf("/go 应当 302，实际 %d（%s）", response.StatusCode, body)
	}
	if location := response.Header.Get("Location"); location != appURL {
		t.Errorf("Location 不对：%q（want %q）", location, appURL)
	}
	if !host.Wait(0.2) {
		t.Error("页面已经 /go 过了，Wait 还回 false")
	}
	var state map[string]any
	_ = json.Unmarshal([]byte(body), &state)
}

func TestSystemSplashStarterRespectsTheNetworkGate(t *testing.T) {
	clientshell.ResetSentinels()
	closedGates := func(string) string { return "" }
	host, err := clientshell.SystemSplashStarter(closedGates)("妙手（DeployFix）")
	if err == nil {
		host.Close()
		t.Fatal("闸门关着却把加载页起出来了")
	}
	if !strings.Contains(err.Error(), clientshell.EnvAllowNetwork) {
		t.Errorf("错误文案要点名闸门：%v", err)
	}
	if calls := clientshell.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着时哨兵必须是 0，实际 %d", calls)
	}
}

// TestShellSplashFlowOpensTheWindowOnTheLoadingPageFirst 钉壳的流程次序。
func TestShellSplashFlowOpensTheWindowOnTheLoadingPageFirst(t *testing.T) {
	f := &fake{
		osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef",
	}
	host := &fakeSplash{url: "http://127.0.0.1:53111/", waitHits: true}
	opened := []string{}
	startedBeforeWindow := false
	said := []string{}
	shell := clientshell.NewShell(f.deps(), clientshell.ShellOptions{
		Config: map[string]any{}, ConfigGiven: true,
		Splash: func(title string) (clientshell.SplashHost, error) { return host, nil },
		WindowOpener: func(request clientshell.WindowOpenRequest) (string, error) {
			for _, call := range f.calls {
				if _, ok := call.Get("start_engine"); ok {
					startedBeforeWindow = true
				}
			}
			opened = append(opened, request.URL)
			return clientshell.WindowNative, nil
		},
		Say: func(message string) { said = append(said, message) },
	})
	session, err := shell.Run(clientshell.RunOptions{Window: true, Block: true})
	if err != nil {
		t.Fatalf("Run 报错：%v", err)
	}
	if startedBeforeWindow {
		t.Error("窗口开在了引擎之后 —— 加载页就没意义了（这正是用户报的那个形状）")
	}
	if len(opened) != 1 || opened[0] != host.url {
		t.Fatalf("窗口没有开在加载页上：%v（want %q）", opened, host.url)
	}
	if len(host.ready) != 1 {
		t.Fatalf("没有把界面地址交给加载页：%v", host.ready)
	}
	want := "http://127.0.0.1:8988/?token=deadbeef"
	if host.ready[0] != want {
		t.Errorf("交给页面的界面地址不对：%q（want %q）", host.ready[0], want)
	}
	if host.closed != 1 {
		t.Errorf("收摊次数不对：%d（应当恰好关一次）", host.closed)
	}
	if session == nil || session.BaseURL != "http://127.0.0.1:8988" || session.Token != "deadbeef" {
		t.Errorf("会话事实不对：%+v", session)
	}
	// 窗口后端要如实记进会话事实（不写的话 CLI 会打「窗口后端：none」，而窗口其实开着）。
	if session.Window != clientshell.WindowNative {
		t.Errorf("Session.Window 没如实记：%q", session.Window)
	}
	if len(host.failed) != 0 {
		t.Errorf("成功那条路上不该有失败文案：%v", host.failed)
	}
	joined := strings.Join(said, "|")
	if !strings.Contains(joined, "加载页已打开") {
		t.Errorf("没如实说「加载页已打开」：%q", joined)
	}
}

func TestShellSplashFlowFallsBackWhenTheWindowTierFails(t *testing.T) {
	f := &fake{
		osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineBase: "http://127.0.0.1:8988", engineToken: "deadbeef",
		browserOK: true, browserRaise: false,
	}
	host := &fakeSplash{url: "http://127.0.0.1:53111/"}
	shell := clientshell.NewShell(f.deps(), clientshell.ShellOptions{
		Config: map[string]any{}, ConfigGiven: true,
		Splash: func(string) (clientshell.SplashHost, error) { return host, nil },
		WindowOpener: func(clientshell.WindowOpenRequest) (string, error) {
			return "", nil // "这一档没有可用的窗口宿主"
		},
	})
	session, err := shell.Run(clientshell.RunOptions{Window: true, Block: true})
	if err != nil {
		t.Fatalf("退回老路不该报错：%v", err)
	}
	if session == nil {
		t.Fatal("退回老路也要把会话事实交回来")
	}
	if host.closed != 1 {
		t.Errorf("退回老路时加载页必须收掉（否则留一个没人看的窗口）：%d", host.closed)
	}
	if len(host.ready) != 0 {
		t.Error("退回老路时不该再往加载页上写东西")
	}
	if session.Window != clientshell.WindowBrowser {
		t.Errorf("老路的降级档不对：%q", session.Window)
	}
}

func TestShellSplashFlowReportsEngineFailureOnThePage(t *testing.T) {
	f := &fake{
		osname: "nt", home: clientshellGoldenHome, config: map[string]any{},
		engineRaise: "闸门未开：DEPLOYFIX_ENGINE_ALLOW_SUBPROCESS=1",
	}
	host := &fakeSplash{url: "http://127.0.0.1:53111/"}
	shell := clientshell.NewShell(f.deps(), clientshell.ShellOptions{
		Config: map[string]any{}, ConfigGiven: true,
		Splash: func(string) (clientshell.SplashHost, error) { return host, nil },
		WindowOpener: func(clientshell.WindowOpenRequest) (string, error) {
			return clientshell.WindowNative, nil
		},
	})
	session, err := shell.Run(clientshell.RunOptions{Window: true, Block: true})
	if err == nil || session != nil {
		t.Fatalf("引擎起不来时必须如实回错：%v %+v", err, session)
	}
	if len(host.failed) != 1 {
		t.Fatalf("失败原因没有写到加载页上：%v", host.failed)
	}
	if !strings.Contains(host.failed[0], "DEPLOYFIX_ENGINE_ALLOW_SUBPROCESS") {
		t.Errorf("页面上的原因没说清是哪道闸门：%q", host.failed[0])
	}
	if host.closed != 1 {
		t.Errorf("失败那条路也要收摊：%d", host.closed)
	}
}

func min(left int, right int) int {
	if left < right {
		return left
	}
	return right
}
