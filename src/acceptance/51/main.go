// 命令：51 —— **远端编排链（P3 第十五块：W8 + W7）的离线全链真机验收**。
//
// 为什么单独一个程序：`acceptance/36` 打的是**生产装配**（钩子接没接上、校验阶段的形状），
// 而"桥 → 编排线 → SSE → 审批回传 → 收尾帧"这**一整条链**要在没有 ssh 的机器上也能跑 ——
// 本机 Windows OpenSSH 在 DSH 沙箱的进程树里被拦（`ssh -V` 返回 255 且零输出），
// 真通道那一段**没有真机证据**，所以这一档只能用**协议级假通道**验：
//
//	① 装配：四条远端钩子 + 三条写路由**已注册**（不再 404）；桥表挂在 System 上；
//	② 全链：POST /api/v1/remote/sessions → 桥起了 → GET …/events（SSE）拿到事件帧 →
//	   POST …/approve（**真回传**，断言假通道真的收到了 `allow=true`）→ 会话终态 DONE →
//	   SSE 以 `_remote_done` 收尾（帧里带 result/error/approvals）；
//	③ 拒绝形状：不存在的桥 → 404「没有这个远端会话」；缺 connection/location → 400；
//	   已有桥但缺 request_id → 400；过期的 request_id → `{"resolved": false}`（不报错）；
//	④ 停止：`{"stopping": true, "bridge_id": …}`（只置标志，远端由编排线自己收尾）；
//	⑤ **W7**：`agentstdio.System` 的 `WorkerFactory` 真的造得出会话执行器
//	   （参考实现 `_default_worker_factory` → `web.app.SessionWorker`；**只造不 Start**，
//	   所以一条真会话都不会跑），且**不再**回「未迁移」；
//	⑥ 零真 ssh：假 opener 只被调用一次、假 probe/假 bootstrap **一次都没被调用**
//	   （`bootstrap=false` 时它们连碰都不该碰）；全程零出网、零子进程、零写用户目录
//	   （数据目录与配置都在 `os.MkdirTemp` 造的临时目录里，HTTP 面走 `httptest`，**不监听端口**）；
//	⑦ 掩码自查：输出里没有这台机器的 home / 用户名 / 主机名。
package main

import (
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/agentstdio"
	"deployfix/src/internal/connections"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/remote"
	"deployfix/src/internal/web"
)

var failures []string

var maskList []string

func check(name string, ok bool, detail ...string) {
	text := ""
	if len(detail) > 0 {
		text = detail[0]
	}
	if ok {
		fmt.Printf("PASS  %s\n", mask(name))
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", mask(name), mask(text))
}

func mask(text string) string {
	out := text
	for _, needle := range maskList {
		if needle != "" {
			out = strings.ReplaceAll(out, needle, "<MASKED>")
		}
	}
	return out
}

func main() {
	maskList = sensitiveValues()
	tmp, err := os.MkdirTemp("", "df-p51-")
	if err != nil {
		fmt.Println("FAIL  建临时目录:", mask(err.Error()))
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	fmt.Printf("平台：%s/%s\n临时目录：%s\n", runtime.GOOS, runtime.GOARCH, mask(tmp))

	world := buildWorld(tmp)
	checkAssembly(world)
	checkRemoteChain(world)
	checkRejections(world)
	checkStopAndStale(world)
	checkNoRealSSH(world)
	checkAgentWorkerFactory(tmp)
	checkMasking(world.frames)

	if len(failures) > 0 {
		fmt.Printf("\nACCEPT_RESULT=FAIL（%d 项）: %s\n", len(failures),
			mask(strings.Join(failures, " / ")))
		os.Exit(1)
	}
	fmt.Println("\nACCEPT_RESULT=PASS")
}

func sensitiveValues() []string {
	out := []string{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = append(out, home)
	}
	for _, name := range []string{"USERNAME", "USER", "LOGNAME"} {
		if value := os.Getenv(name); value != "" && len(value) >= 3 {
			out = append(out, value)
		}
	}
	if host, err := os.Hostname(); err == nil && len(host) >= 3 {
		out = append(out, host)
	}
	return out
}

// ── 世界：生产 `web.Build` + **协议级假远端**（唯一被替换的是"真 ssh"那一段）────────

// fakeRemote 是这一轮的"远端"：协议级假通道 + 假 opener + 假探测/假推包（后两者必须**零调用**）。
type fakeRemote struct {
	mu        sync.Mutex
	opens     int
	probeCall int
	pushCall  int
	channel   *fakeChannel
	// 每开一条通道就给一个新假通道（重连那条路要能各自记账）。
	channels []*fakeChannel
}

func (f *fakeRemote) opener(target remote.Target) (connections.DeployChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens++
	channel := newFakeChannel()
	f.channels = append(f.channels, channel)
	f.channel = channel
	return channel, nil
}

func (f *fakeRemote) counts() (int, int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens, f.probeCall, f.pushCall
}

// fakeChannel 协议级假通道：脚本化事件 + 记下审批回传。
type fakeChannel struct {
	mu        sync.Mutex
	events    []map[string]any
	calls     []string
	approvals []map[string]any
	closes    int
	responded chan struct{}
}

func newFakeChannel() *fakeChannel {
	return &fakeChannel{
		responded: make(chan struct{}),
		events: []map[string]any{
			{"type": "state", "seq": 1, "payload": map[string]any{"state": "DEPLOY"}},
			{"type": "log", "seq": 2, "payload": map[string]any{"text": "离线假远端在跑"}},
			{"approval": true, "seq": 3, "request_id": "r51", "tier": 2, "danger": false,
				"detail": "systemctl restart app"},
		},
	}
}

func (c *fakeChannel) record(what string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, what)
}

func (c *fakeChannel) Call(method string, params *pyjson.Object) (map[string]any, error) {
	c.record("call:" + method)
	switch method {
	case "session.start":
		return map[string]any{"session_id": "s51", "location": "/srv/app"}, nil
	case "session.list":
		return map[string]any{"sessions": []any{map[string]any{
			"id": "s51", "state": "DONE", "summary": "离线假远端收尾"}}}, nil
	}
	return map[string]any{}, nil
}

func (c *fakeChannel) ReadEvent() (map[string]any, bool, error) {
	c.record("read_event")
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.events) == 0 {
		return nil, false, nil
	}
	item := c.events[0]
	c.events = c.events[1:]
	return item, true, nil
}

func (c *fakeChannel) RespondApproval(params map[string]any, allow bool) error {
	c.record("respond_approval")
	c.mu.Lock()
	c.approvals = append(c.approvals, map[string]any{
		"request_id": params["request_id"], "session_id": params["session_id"], "allow": allow})
	channel := c.responded
	c.mu.Unlock()
	select {
	case <-channel:
	default:
		close(channel)
	}
	return nil
}

func (c *fakeChannel) Close() int {
	c.record("close")
	c.mu.Lock()
	c.closes++
	c.mu.Unlock()
	return 0
}

func (c *fakeChannel) SetOnApproval(func(map[string]any) bool) {}

func (c *fakeChannel) CapabilitiesMap() map[string]any { return nil }

func (c *fakeChannel) approvalsSeen() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]any{}, c.approvals...)
}

// world 是这一轮的装配面（System + 假远端 + 已收下来的 SSE 帧）。
type world struct {
	system  *web.System
	fake    *fakeRemote
	handler http.Handler
	frames  string
}

func buildWorld(tmp string) *world {
	store, err := web.OpenSessions(tmp)
	if err != nil {
		fmt.Println("FAIL  开会话库:", mask(err.Error()))
		os.Exit(1)
	}
	fake := &fakeRemote{}
	system := web.Build(web.SystemOptions{
		Version:    "0.0.0-accept51",
		Home:       tmp,
		ConfigFile: filepath.Join(tmp, "config.toml"),
		Token:      func() string { return "tok" },
		PID:        5151,
		GateEnv:    func(string) string { return "" },
		Sessions:   store,
		Environ:    func() map[string]string { return map[string]string{} },
		// **只替换"真 ssh"那一段**：注册表是假件（一台名为 box 的目标），通道是协议级假件；
		// 编排线本体（`connections.DeployEntry`）与审批策略都还是生产实现。
		RemoteDeploy: &web.RemoteDeployDeps{
			Registry: func(name string, config map[string]any) (connections.Entry, error) {
				if name != "box" {
					return connections.Entry{}, fmt.Errorf("没有这个目标：%s。已登记：box", name)
				}
				entry := connections.NewEntry()
				entry.Name = "box"
				entry.Host = "box.example.invalid"
				entry.User = "tester"
				return entry, nil
			},
			Wiring: connections.DeployWiring{
				OpenChannel: fake.opener,
				Probe: func(remote.Target) (remote.ProbeResult, error) {
					fake.mu.Lock()
					fake.probeCall++
					fake.mu.Unlock()
					return remote.ProbeResult{}, nil
				},
				BootstrapRemote: func(remote.Target, string, bool, func(string)) error {
					fake.mu.Lock()
					fake.pushCall++
					fake.mu.Unlock()
					return nil
				},
			},
		},
	})
	return &world{system: system, fake: fake, handler: system.Handler()}
}

// ── ① 装配 ─────────────────────────────────────────────────────────────────────

func checkAssembly(w *world) {
	deps := w.system.Deps
	check("①.1 远端编排链四条钩子已接（三条写 + 事件流）",
		deps.RemoteEvents != nil && deps.RemoteSessionStart != nil &&
			deps.RemoteSessionApprove != nil && deps.RemoteSessionStop != nil,
		fmt.Sprintf("events=%v start=%v approve=%v stop=%v",
			deps.RemoteEvents != nil, deps.RemoteSessionStart != nil,
			deps.RemoteSessionApprove != nil, deps.RemoteSessionStop != nil))
	check("①.2 桥表挂在 System 上", w.system.RemoteBridges != nil, "")
	check("①.3 三条写路由**已注册**（不再 404 Not Found）",
		!strings.Contains(bodyOf(w.handler, "POST", "/api/v1/remote/sessions", `{"name":"box"}`),
			"Not Found") &&
			!strings.Contains(bodyOf(w.handler, "POST", "/api/v1/remote/sessions/r1/approve",
				`{}`), "Not Found") &&
			!strings.Contains(bodyOf(w.handler, "POST", "/api/v1/remote/sessions/r1/stop",
				`{}`), "Not Found"), "仍有路由回 Not Found")
}

// ── ② 全链 ────────────────────────────────────────────────────────────────────

func checkRemoteChain(w *world) {
	status, body := request(w.handler, "POST", "/api/v1/remote/sessions",
		`{"connection":"box","location":"/srv/app","mission":"bringup"}`)
	decoded, _ := pyjson.DecodeObject([]byte(body))
	bridgeID := ""
	if decoded != nil {
		value, _ := decoded.Get("bridge_id")
		bridgeID, _ = value.(string)
	}
	check("②.1 起桥：200 + `r`+10hex 的 bridge_id + connection/location/mission 三格",
		status == 200 && isBridgeID(bridgeID) && strings.Contains(body, `"connection":"box"`) &&
			strings.Contains(body, `"location":"/srv/app"`) &&
			strings.Contains(body, `"mission":"bringup"`),
		fmt.Sprintf("status=%d body=%s", status, shorten(body, 300)))

	// 事件流在**另一个 goroutine** 里读到底（它会在桥收尾后自然结束）。
	done := make(chan string, 1)
	go func() {
		_, frames := request(w.handler, "GET",
			"/api/v1/remote/sessions/"+bridgeID+"/events?after=0", "")
		done <- frames
	}()

	// 等桥挂出待裁决的审批（`Approvals()` 里 `resolved=false` 的那一条），再回传。
	requestID := waitPendingApproval(w, bridgeID)
	check("②.2 假远端的审批请求**真的进了本机 UI**（桥里有未决记录）", requestID == "r51",
		fmt.Sprintf("request_id=%q", requestID))

	status, body = request(w.handler, "POST",
		"/api/v1/remote/sessions/"+bridgeID+"/approve",
		`{"request_id":"`+requestID+`","allow":true}`)
	check("②.3 审批回传 → 200 + `{\"resolved\":true}`",
		status == 200 && body == `{"resolved":true}`, fmt.Sprintf("status=%d body=%s", status, body))

	// 桥收尾 → SSE 结束。
	select {
	case w.frames = <-done:
	case <-time.After(15 * time.Second):
		w.frames = ""
	}
	frames := parseSSE(w.frames)
	check("②.4 SSE 帧序列含三条事件 + 收尾帧 `_remote_done`",
		hasFrameType(frames, "state") && hasFrameType(frames, "log") &&
			hasFrameType(frames, "_remote_done") && strings.Contains(w.frames, "id: 1\n"),
		shorten(w.frames, 500))

	// 假通道真的收到了回传（**这是"审批走了本地策略"的硬证据**）。
	seen := []map[string]any{}
	if channel := w.fake.channelNow(); channel != nil {
		seen = channel.approvalsSeen()
	}
	check("②.5 假远端收到了 `approval.resolve`（allow=true + 正确的 session_id/request_id）",
		len(seen) == 1 && seen[0]["allow"] == true && seen[0]["request_id"] == "r51" &&
			seen[0]["session_id"] == "s51", fmt.Sprintf("%v", seen))

	finale := frameOfType(frames, "_remote_done")
	result := resultOf(finale)
	check("②.6 `_remote_done` 的 result：state=DONE / ok=true / session_id=s51 / 事件 3 条",
		result != nil && pyText(result["state"]) == "DONE" && pyText(result["ok"]) == "true" &&
			pyText(result["session_id"]) == "s51" && pyText(result["event_count"]) == "3",
		pyjson.CanonicalString(finale))
	check("②.7 收尾帧带 approvals（计数 1）与空 error",
		finale != nil && pyText(payloadOf(finale)["error"]) == "" &&
			len(asList(payloadOf(finale)["approvals"])) == 1,
		pyjson.CanonicalString(finale))
	check("②.8 桥已收尾（done）+ 假通道被关掉",
		bridgeDone(w, bridgeID) && w.fake.closesNow() >= 1,
		fmt.Sprintf("done=%v closes=%d", bridgeDone(w, bridgeID), w.fake.closesNow()))
}

// ── ③ 拒绝形状 ────────────────────────────────────────────────────────────────

func checkRejections(w *world) {
	check("③.1 不存在的桥：events / approve / stop 三条都 404「没有这个远端会话」",
		matches(w.handler, "GET", "/api/v1/remote/sessions/rx/events", "", 404,
			"没有这个远端会话：rx") &&
			matches(w.handler, "POST", "/api/v1/remote/sessions/rx/approve", `{"request_id":"a"}`,
				404, "没有这个远端会话：rx") &&
			matches(w.handler, "POST", "/api/v1/remote/sessions/rx/stop", `{}`, 404,
				"没有这个远端会话：rx"))
	check("③.2 起会话缺 connection/location → 400「需要 connection 与 location」",
		matches(w.handler, "POST", "/api/v1/remote/sessions", `{}`, 400,
			"需要 connection 与 location") &&
			matches(w.handler, "POST", "/api/v1/remote/sessions", `{"connection":"box"}`,
				400, "需要 connection 与 location"))
	check("③.3 注册表里没有的目标 → **404** + 原样文案（不是 500、不是假装成功）",
		matches(w.handler, "POST", "/api/v1/remote/sessions",
			`{"connection":"nope","location":"/srv/app"}`, 404, "没有这个目标：nope"))
	check("③.4 拒绝形状是 `{\"error\":{\"code\":-32602,…}}`（不是 FastAPI 的 `{\"detail\":…}`）",
		strings.Contains(bodyOf(w.handler, "POST", "/api/v1/remote/sessions", `{}`),
			`"error":{"code":-32602`), "")
}

// ── ④ 停止 / 过期审批 ─────────────────────────────────────────────────────────

func checkStopAndStale(w *world) {
	status, body := request(w.handler, "POST", "/api/v1/remote/sessions",
		`{"connection":"box","location":"/srv/app2"}`)
	decoded, _ := pyjson.DecodeObject([]byte(body))
	bridgeID := ""
	if decoded != nil {
		value, _ := decoded.Get("bridge_id")
		bridgeID, _ = value.(string)
	}
	check("④.1 第二条桥（只给了 connection/location，mission 走默认 bringup）",
		status == 200 && isBridgeID(bridgeID) && strings.Contains(body, `"mission":"bringup"`),
		shorten(body, 300))

	status, body = request(w.handler, "POST", "/api/v1/remote/sessions/"+bridgeID+"/stop", "")
	check("④.2 停止 → `{\"stopping\":true,\"bridge_id\":…}`（只置标志，远端由编排线收尾）",
		status == 200 && body == `{"stopping":true,"bridge_id":"`+bridgeID+`"}`,
		fmt.Sprintf("status=%d body=%s", status, body))

	status, body = request(w.handler, "POST", "/api/v1/remote/sessions/"+bridgeID+"/approve",
		`{"request_id":"nope","allow":true}`)
	check("④.3 过期/伪造的 request_id → 200 + `{\"resolved\":false}`（**不报错**，与本地同一语义）",
		status == 200 && body == `{"resolved":false}`, fmt.Sprintf("status=%d body=%s", status, body))

	status, body = request(w.handler, "POST", "/api/v1/remote/sessions/"+bridgeID+"/approve",
		`{"allow":true}`)
	check("④.4 已有桥但缺 request_id → 400「需要 request_id」",
		status == 400 && strings.Contains(body, "需要 request_id"),
		fmt.Sprintf("status=%d body=%s", status, body))

	// **等第二条桥收尾再让 ⑥ 数通道**：`Start` 只负责起 goroutine，"开通道"发生在后台
	// —— 不等就数会变成一条**看机器快慢的**判据（第一版实测：同一次运行里时红时绿）。
	check("④.5 第二条桥（被 stop 之后）也能自己收尾", waitBridgeDone(w, bridgeID, 5*time.Second),
		fmt.Sprintf("done=%v", bridgeDone(w, bridgeID)))
}

// ── ⑤ W7：会话执行器工厂 ──────────────────────────────────────────────────────

func checkAgentWorkerFactory(tmp string) {
	deps := agentstdio.System(agentstdio.SystemOptions{
		Version:    "0.0.0-accept51",
		Home:       tmp,
		ConfigPath: filepath.Join(tmp, "config.toml"),
		Stdin:      strings.NewReader(""),
		Stdout:     io.Discard,
		Stderr:     io.Discard,
		GateEnv:    func(string) string { return "" },
	})
	// **只造不 Start**：`Start()` 才会起后台会话（那会真跑生产 Runner）—— 这里验的是"装配"。
	worker, err := deps.WorkerFactory("s51", "/srv/app", "bringup", true)
	text := ""
	if err != nil {
		text = err.Error()
	}
	check("⑤.1 W7：`WorkerFactory` 真的造得出会话执行器（不再回「未迁移」）",
		worker != nil && !strings.Contains(text, "未迁移") &&
			!strings.Contains(text, "SessionWorker"),
		fmt.Sprintf("worker=%v err=%s", worker != nil, mask(text)))
	if worker == nil {
		return
	}
	check("⑤.2 执行器的 session_id 原样接上、且还没起（Done=false / 队列空）",
		worker.SessionID() == "s51" && !worker.Done() && len(worker.Queue()) == 0,
		fmt.Sprintf("id=%s done=%v queue=%d", worker.SessionID(), worker.Done(),
			len(worker.Queue())))
	// 取消一条**没 Start 过**的会话：置标志（不 panic、不返回假成功之外的东西）。
	check("⑤.3 未 Start 的会话 `Cancel` 可调用且不 panic（返回 bool）",
		func() (ok bool) {
			defer func() { ok = recover() == nil }()
			_ = worker.Cancel()
			return true
		}(), "")
}

// ── ⑥ 零真 ssh（**这一轮的硬纪律**：假 opener 是唯一通道，假 probe/假推包一次都不许被调用）──

func checkNoRealSSH(w *world) {
	opens, probes, pushes := w.fake.counts()
	check("⑥.1 两条桥各开一次通道（假 opener 命中 2 次）—— 全程没有真 ssh",
		opens == 2, fmt.Sprintf("opens=%d", opens))
	check("⑥.2 `bootstrap=false` 时假 probe / 假推包**一次都没被调用**（连碰都不该碰）",
		probes == 0 && pushes == 0, fmt.Sprintf("probe=%d bootstrap=%d", probes, pushes))
}

// ── ⑦ 掩码自查 ────────────────────────────────────────────────────────────────

// checkMasking 收下来的 SSE 帧里不许出现这台机器的 home / 用户名 / 主机名。
func checkMasking(frames string) {
	leaked := []string{}
	for _, needle := range maskList {
		if needle == "" || len(needle) < 3 {
			continue
		}
		if strings.Contains(frames, needle) {
			leaked = append(leaked, "<敏感值 "+fmt.Sprint(len(needle))+" 字符>")
		}
	}
	check("⑦.1 收下来的 SSE 帧里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑦.2 帧真的收下来了（空帧串会让 ⑦.1 变成永远绿的摆设）",
		strings.Contains(frames, "data: ") && strings.Contains(frames, "_remote_done"),
		shorten(frames, 200))
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func request(handler http.Handler, method string, path string, body string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder.Code, recorder.Body.String()
}

func matches(handler http.Handler, method string, path string, body string,
	status int, needle string) bool {
	gotStatus, gotBody := request(handler, method, path, body)
	return gotStatus == status && strings.Contains(gotBody, needle)
}

func bodyOf(handler http.Handler, method string, path string, body string) string {
	_, got := request(handler, method, path, body)
	return got
}

func isBridgeID(value string) bool {
	if !strings.HasPrefix(value, "r") || len(value) != 11 {
		return false
	}
	_, err := hex.DecodeString(value[1:])
	return err == nil
}

// waitPendingApproval 轮询桥表，等第一条**未决**审批的 request_id（最多 5 秒）。
func waitPendingApproval(w *world, bridgeID string) string {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		bridge, present := w.system.RemoteBridges.Get(bridgeID)
		if present && bridge != nil {
			for _, item := range bridge.Approvals() {
				record, ok := item.(*pyjson.Object)
				if !ok {
					continue
				}
				value, _ := record.Get("resolved")
				if pyText(value) == "false" {
					if id, found := record.Get("request_id"); found {
						return pyText(id)
					}
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ""
}

func bridgeDone(w *world, bridgeID string) bool {
	bridge, present := w.system.RemoteBridges.Get(bridgeID)
	return present && bridge != nil && bridge.Done()
}

// waitBridgeDone 等一条桥自己收尾（`Start` 只起 goroutine，收尾是异步的）。
func waitBridgeDone(w *world, bridgeID string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if bridgeDone(w, bridgeID) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return bridgeDone(w, bridgeID)
}

func (f *fakeRemote) channelNow() *fakeChannel {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.channel
}

func (f *fakeRemote) closesNow() int {
	channel := f.channelNow()
	if channel == nil {
		return 0
	}
	channel.mu.Lock()
	defer channel.mu.Unlock()
	return channel.closes
}

// parseSSE 把 SSE 正文拆成 `data:` 行里的 JSON 对象（帧 = 空行分隔）。
func parseSSE(text string) []*pyjson.Object {
	out := []*pyjson.Object{}
	for _, block := range strings.Split(text, "\n\n") {
		for _, line := range strings.Split(block, "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			obj, err := pyjson.DecodeObject([]byte(strings.TrimPrefix(line, "data: ")))
			if err == nil {
				out = append(out, obj)
			}
		}
	}
	return out
}

func hasFrameType(frames []*pyjson.Object, kind string) bool {
	return frameOfType(frames, kind) != nil
}

func frameOfType(frames []*pyjson.Object, kind string) *pyjson.Object {
	for _, frame := range frames {
		value, _ := frame.Get("type")
		if pyText(value) == kind {
			return frame
		}
	}
	return nil
}

func payloadOf(frame *pyjson.Object) map[string]any {
	if frame == nil {
		return map[string]any{}
	}
	value, _ := frame.Get("payload")
	obj, _ := value.(*pyjson.Object)
	if obj == nil {
		return map[string]any{}
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

func resultOf(frame *pyjson.Object) map[string]any {
	value := payloadOf(frame)["result"]
	obj, _ := value.(*pyjson.Object)
	if obj == nil {
		return nil
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

func asList(value any) []any {
	items, _ := value.([]any)
	return items
}

func pyText(value any) string {
	switch item := value.(type) {
	case nil:
		return ""
	case string:
		return item
	case bool:
		if item {
			return "true"
		}
		return "false"
	default:
		return pyjson.CanonicalString(item)
	}
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
