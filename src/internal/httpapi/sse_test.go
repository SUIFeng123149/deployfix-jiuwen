package httpapi_test

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
)

// 这一组是 SSE 活流的**纪律**测试（金标负责帧字节，这里负责金标看不见的三件事）：
//
//  1. **活流不许绕过闸门** —— 闸门关着时第一帧必须是"未执行（闸门未开：…）"，
//     而生产原语一次都不许被调用（落痕哨兵 `selfcheck.ExternalCalls()` 恒 0）；
//  2. **活流必须能被关掉** —— ctx 取消 / 客户端断开要立刻退出，绝不挂死；
//  3. 心跳帧的形状（`data: {"type":"_hb","seq":0}\n\n`，**没有 `id:` 行**）。

// withFastHeartbeat 把心跳间隔调到毫秒级（单测不能真等 10 秒），跑完还原。
func withFastHeartbeat(t *testing.T, interval time.Duration) {
	t.Helper()
	saved := httpapi.SSEHeartbeat
	httpapi.SSEHeartbeat = interval
	t.Cleanup(func() { httpapi.SSEHeartbeat = saved })
}

// TestGateAuditEmitsNotExecutedFrames：闸门关着 → 每个关着的闸门一帧"未执行"，且**没有任何动作**。
func TestGateAuditEmitsNotExecutedFrames(t *testing.T) {
	gateEnv := func(string) string { return "" } // 全关
	notes := []string{}
	closed := httpapi.GateAudit(gateEnv, func(message string) {
		notes = append(notes, message)
	},
		httpapi.GateSpec{Env: selfcheck.EnvAllowSubprocess, What: "环境自检"},
		httpapi.GateSpec{Env: selfcheck.EnvAllowNetwork, What: "本地模型探测"},
		httpapi.GateSpec{Env: selfcheck.EnvAllowWrite, What: "自动修复写盘"},
	)
	if len(closed) != 3 || len(notes) != 3 {
		t.Fatalf("三道闸门都关着 → 必须三帧：closed=%v notes=%v", closed, notes)
	}
	for _, want := range []string{
		"环境自检未执行（闸门未开：DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1）",
		"本地模型探测未执行（闸门未开：DEPLOYFIX_SELFCHECK_ALLOW_NETWORK=1）",
		"自动修复写盘未执行（闸门未开：DEPLOYFIX_SELFCHECK_ALLOW_WRITE=1）",
	} {
		found := false
		for _, note := range notes {
			if note == want {
				found = true
			}
		}
		if !found {
			t.Errorf("少了这一帧：%q（实际 %v）", want, notes)
		}
	}
	// 闸门开着的那一档：不推帧、也不出现在返回值里。
	open := httpapi.GateAudit(func(string) string { return "1" }, func(string) {},
		httpapi.GateSpec{Env: selfcheck.EnvAllowSubprocess, What: "环境自检"})
	if len(open) != 0 {
		t.Errorf("闸门开着时不该推「未执行」帧：%v", open)
	}
	// `1`/`true`/`yes`/`on` 与全仓库同一口径（`TRUE` 也认）。
	if got := httpapi.GateAudit(func(string) string { return "TRUE" }, nil,
		httpapi.GateSpec{Env: selfcheck.EnvAllowSubprocess, What: "环境自检"}); len(got) != 0 {
		t.Errorf("`TRUE` 应当算开着：%v", got)
	}
	if got := httpapi.GateAudit(func(string) string { return "0" }, nil,
		httpapi.GateSpec{Env: selfcheck.EnvAllowSubprocess, What: "环境自检"}); len(got) != 1 {
		t.Errorf("`0` 应当算关着：%v", got)
	}
}

// TestSelfcheckStreamIsGateHonestAndTouchesNothing：端到端（httptest，**不监听端口**）。
//
// `/api/selfcheck/start` 出来的活流，闸门关着时：帧序列 = 三道闸门各一帧"未执行" + 一条
// `job_done`；而生产原语（`selfcheck.System` 的 Proc / 出网 / 写盘）**一次都没被调用**。
func TestSelfcheckStreamIsGateHonestAndTouchesNothing(t *testing.T) {
	selfcheck.ResetSentinels()
	deps := selfcheck.System(selfcheck.SystemOptions{GateEnv: func(string) string { return "" }})
	jobs := httpapi.NewProgressJobs(nil, 0)
	handler := httpapi.New(httpapi.Deps{
		Version:       "0.0.0-test",
		Token:         func() string { return "tok" },
		GateEnv:       func(string) string { return "" },
		SelfcheckJobs: jobs,
		// 工作体只在闸门**开着**时才该做真动作；闸门关着时它自己也要如实回"未执行"。
		SelfcheckWork: func(location string, fix bool, progress func(string)) (any, error) {
			// 生产原语在这里被调用一次：闸门关着 → 原语自己也不许起进程（第二道保险）。
			_, _ = deps.Proc([]string{"docker", "info"}, 5, nil, false)
			return map[string]any{"blocked": true, "not_executed": true}, nil
		},
	}).Handler()

	start := httptest.NewRequest("POST", "/api/selfcheck/start", strings.NewReader("{}"))
	start.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, start)
	if recorder.Code != 200 {
		t.Fatalf("/api/selfcheck/start 应当回 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	payload, err := pyjson.DecodeObject(recorder.Body.Bytes())
	if err != nil {
		t.Fatalf("响应不是 JSON：%v", err)
	}
	jobID, _ := payload.Get("job_id")
	text, _ := jobID.(string)
	if !strings.HasPrefix(text, "j") || len(text) != 11 {
		t.Fatalf("job_id 形状应当是 `j` + 10 位十六进制，实际 %q", text)
	}
	kind, _ := payload.Get("kind")
	if kind != "transient" {
		t.Errorf("自检是**临时会话**（kind=transient），实际 %v", kind)
	}

	queue, ok := jobs.Lookup(text)
	if !ok {
		t.Fatal("刚起的任务必须查得到")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !queue.Done() && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if !queue.Done() {
		t.Fatal("任务没在 5 秒内收尾（工作体卡住了？）")
	}

	stream := httptest.NewRequest("GET", "/api/selfcheck/"+text+"/events", strings.NewReader(""))
	stream.Header.Set("X-DeployFix-Token", "tok")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, stream)
	frames := splitSSEFrames(out.Body.String())
	if len(frames) != 4 {
		t.Fatalf("闸门关着 → 3 帧未执行 + 1 帧 job_done，实际 %d 帧：%v", len(frames), frames)
	}
	for index, want := range []string{
		"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1", "DEPLOYFIX_SELFCHECK_ALLOW_NETWORK=1",
		"DEPLOYFIX_SELFCHECK_ALLOW_WRITE=1",
	} {
		if !strings.Contains(frames[index], "未执行（闸门未开："+want+"）") {
			t.Errorf("第 %d 帧应当是闸门帧：%s", index+1, frames[index])
		}
		if !strings.HasPrefix(frames[index], "id: ") {
			t.Errorf("闸门帧也要带 `id:` 行（它是队列里的事件）：%s", frames[index])
		}
	}
	if !strings.Contains(frames[3], `"type": "job_done"`) ||
		!strings.Contains(frames[3], `"not_executed": true`) {
		t.Errorf("最后一帧应当是工作体的结论：%s", frames[3])
	}
	// **落痕哨兵**：闸门关着时一次子进程 / 一次出网 / 一次写盘都不许发生。
	if calls := selfcheck.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却真起了 %d 次子进程（活流绕过了闸门）", calls)
	}
	if calls := selfcheck.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却真出了 %d 次网", calls)
	}
	if calls := selfcheck.WriteCalls(); calls != 0 {
		t.Errorf("闸门关着却真写了 %d 次盘", calls)
	}
}

// TestStreamHeartbeatsThenStopsOnContextCancel：活流**能被关掉**，且空闲时发心跳。
//
// 这条挡的是最危险的一种写法：`for { wait(10s) }` 里不认 ctx → 客户端断开也永远不返回
// （单测会挂死、真机上会攒住 goroutine）。
func TestStreamHeartbeatsThenStopsOnContextCancel(t *testing.T) {
	withFastHeartbeat(t, 5*time.Millisecond)
	queue := httpapi.NewEventQueue() // 空且**没有** Close → 只能靠 ctx 收场
	handler := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test",
		Token:   func() string { return "tok" },
		SessionEvents: func(string) (*httpapi.EventQueue, bool) {
			return queue, true
		},
	}).Handler()

	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest("GET", "/api/sessions/s1/events", strings.NewReader("")).
		WithContext(ctx)
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	go func() {
		time.Sleep(60 * time.Millisecond)
		cancel()
	}()
	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(recorder, request)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ctx 取消后处理器没有退出（活流挂死了）")
	}
	body := recorder.Body.String()
	if !strings.HasPrefix(body, "data: {\"type\":\"_hb\",\"seq\":0}\n\n") {
		t.Fatalf("空闲时应当先发心跳帧（没有 `id:` 行）：%q", body)
	}
	if strings.Contains(body, "id: ") {
		t.Errorf("心跳帧不该带 `id:` 行：%q", body)
	}
	if got := recorder.Header().Get("Content-Type"); got != "text/event-stream; charset=utf-8" {
		t.Errorf("Content-Type 应当是 `text/event-stream; charset=utf-8`，实际 %q", got)
	}
	// 一条事件都不该凭空出现。
	if count := strings.Count(body, "data: {\"type\":\"_hb\""); count < 1 {
		t.Errorf("心跳次数不对：%d", count)
	}
}

// TestRemoteStreamFinaleHasNoIdAndReplaysSeqZero：远端桥的两条契约。
//
//   - 收尾帧 `_remote_done` **没有 `id:` 行**；
//   - `seq=0` 的事件**不参与补发过滤**（`if seq and seq <= after`）→ `?after=1` 时照样补发。
func TestRemoteStreamFinaleHasNoIdAndReplaysSeqZero(t *testing.T) {
	stream := httpapi.NewRemoteStream()
	stream.Push(pyjson.NewObjectFrom(pyjson.F("type", "step"), pyjson.F("seq", 1),
		pyjson.F("payload", pyjson.NewObjectFrom(pyjson.F("text", "one")))))
	stream.Push(pyjson.NewObjectFrom(pyjson.F("type", "step"), pyjson.F("seq", 0),
		pyjson.F("payload", pyjson.NewObjectFrom(pyjson.F("text", "zero")))))
	stream.Close(nil, "", nil)
	handler := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test",
		Token:   func() string { return "tok" },
		RemoteEvents: func(string) (*httpapi.RemoteStream, bool) {
			return stream, true
		},
	}).Handler()

	request := httptest.NewRequest("GET", "/api/v1/remote/sessions/r1/events?after=1",
		strings.NewReader(""))
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	frames := splitSSEFrames(recorder.Body.String())
	if len(frames) != 2 {
		t.Fatalf("`?after=1` → 只有 seq=0 那条照发 + 收尾帧 = 2 帧（seq=1 被过滤），实际 %d：%v",
			len(frames), frames)
	}
	if !strings.HasPrefix(frames[0], "id: 0\n") {
		t.Errorf("seq=0 的事件不参与补发过滤（照样补发）：%s", frames[0])
	}
	if strings.HasPrefix(frames[1], "id: ") {
		t.Errorf("收尾帧 **不许** 带 `id:` 行：%s", frames[1])
	}
	if !strings.HasPrefix(frames[1], `data: {"type": "_remote_done", "seq": 0, `) {
		t.Errorf("收尾帧的形状不对：%s", frames[1])
	}
	if !strings.Contains(frames[1], `"approvals": []`) {
		t.Errorf("收尾帧的 approvals 必须是 `[]`（不是 null）：%s", frames[1])
	}
}

// TestProgressJobsPrunesFinishedAfterTTL：临时会话按 TTL 回收（对应 `_prune_jobs`）。
func TestProgressJobsPrunesFinishedAfterTTL(t *testing.T) {
	now := time.Now()
	jobs := httpapi.NewProgressJobs(func() time.Time { return now }, time.Second)
	jobID := jobs.Start(func(func(string)) (any, error) { return map[string]any{"ok": true}, nil })
	queue, ok := jobs.Lookup(jobID)
	if !ok {
		t.Fatal("刚起的任务必须查得到")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !queue.Done() && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if !queue.Done() {
		t.Fatal("任务没在 5 秒内收尾")
	}
	// 还没过 TTL → 留着（客户端断线重连要能拉到结果）
	if _, ok := jobs.Lookup(jobID); !ok {
		t.Error("TTL 之内不该回收")
	}
	// 一条**还没结束**的任务（TTL 再久也不许回收）。
	jobs.Adopt("jrunning", httpapi.NewEventQueue())
	now = now.Add(2 * time.Second)
	// 参考实现是在**起下一个任务时**顺带回收（`selfcheck_start` 里的 `_prune_jobs()`）。
	jobs.Start(func(func(string)) (any, error) { return map[string]any{"ok": true}, nil })
	if _, ok := jobs.Lookup(jobID); ok {
		t.Error("过了 TTL 的终态任务必须回收")
	}
	if _, ok := jobs.Lookup("jrunning"); !ok {
		t.Error("还没结束的任务不许被回收")
	}
}

// TestSSEEndpointsAreNotFoundWhenUnwired：三条活流的**未命中形状**（没有钩子 / 查不到 id）。
func TestSSEEndpointsAreNotFoundWhenUnwired(t *testing.T) {
	handler := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test",
		Token:   func() string { return "tok" },
	}).Handler()
	for _, row := range []struct{ path, want string }{
		{"/api/sessions/s1/events", "Not Found"},
		{"/api/selfcheck/j1/events", "Not Found"},
		{"/api/v1/remote/sessions/r1/events", "Not Found"},
	} {
		request := httptest.NewRequest("GET", row.path, strings.NewReader(""))
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != 404 || !strings.Contains(recorder.Body.String(), row.want) {
			t.Errorf("%s（没钩子）应当 404，实际 %d：%s", row.path, recorder.Code, recorder.Body.String())
		}
	}
}

// TestSSEEndpointsNeedTokenOrQueryToken：v1 面的活流必须过鉴权，**`?token=` 与请求头同权**
// （浏览器 `EventSource` 不能设请求头 —— 只认头就等于"事件流永远 401"）。
//
// 同时钉住一条**本身就是契约的差异**：`/api/sessions/*` 与 `/api/selfcheck/*` 是**遗留路径**，
// 不在中间件范围内（金标用例 `sessions_without_token` 钉的就是这条）—— 迁移时"顺手统一"就把契约改了。
func TestSSEEndpointsNeedTokenOrQueryToken(t *testing.T) {
	jobs := httpapi.NewProgressJobs(nil, 0)
	settled := httpapi.NewEventQueue()
	settled.Close()
	jobs.Adopt("j1", settled)
	remote := httpapi.NewRemoteStream()
	remote.Close(nil, "", nil)
	handler := httpapi.New(httpapi.Deps{
		Version:       "0.0.0-test",
		Token:         func() string { return "tok" },
		SelfcheckJobs: jobs,
		RemoteEvents:  func(string) (*httpapi.RemoteStream, bool) { return remote, true },
	}).Handler()

	call := func(path string) int {
		request := httptest.NewRequest("GET", path, strings.NewReader(""))
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder.Code
	}
	if code := call("/api/v1/remote/sessions/r1/events"); code != 401 {
		t.Errorf("无 token 的 v1 活流必须 401，实际 %d", code)
	}
	if code := call("/api/v1/remote/sessions/r1/events?token=nope"); code != 401 {
		t.Errorf("错 token 必须 401，实际 %d", code)
	}
	if code := call("/api/v1/remote/sessions/r1/events?token=tok"); code != 200 {
		t.Errorf("`?token=` 应当与请求头同权，实际 %d", code)
	}
	// 遗留路径（`/api/...`）本来就不过中间件 —— 这条差异是契约。
	if code := call("/api/selfcheck/j1/events"); code != 200 {
		t.Errorf("`/api/selfcheck/*` 是遗留路径（不在 v1 中间件范围内），实际 %d", code)
	}
	if code := call("/api/v1/health"); code != 200 {
		t.Errorf("以 `/health` 结尾的免鉴权，实际 %d", code)
	}
}

// TestConnectionsProbeIsGateHonestAndNeverRunsSsh：探测端点在**未登记**与**闸门关着**两档下的行为。
//
//   - 未登记 → 404，**一步都不探**（连 `ssh -V` 都不跑）；
//   - 已登记但闸门关着 → 200 且 `reachable=false` + 点名环境变量的"未执行"，**一个进程都没起**
//     （注入的 `Run` 会在此断言失败 —— 真跑一次就是事故源，§10.4 第 55 条）。
func TestConnectionsProbeIsGateHonestAndNeverRunsSsh(t *testing.T) {
	home := t.TempDir()
	cxDeps := connectionsDepsForProbeTest(t, home)
	ran := 0
	wiring := &httpapi.ConnectionsWiring{
		Deps:    cxDeps,
		GateEnv: func(string) string { return "" }, // 闸门关着
		Run: func(argv []string, _ int) httpapi.RunResult {
			ran++
			t.Errorf("闸门关着时不许起子进程：%v", argv)
			return httpapi.RunResult{NotFound: true}
		},
		ImportPrivateKey: func(string, string) (string, error) { return "", nil },
		StoreSecret:      func(string, string) bool { return true },
	}
	wiring.Require()
	handler := httpapi.New(httpapi.Deps{
		Version:     "0.0.0-test",
		Token:       func() string { return "tok" },
		Connections: wiring,
	}).Handler()

	probe := func(name string) *httptest.ResponseRecorder {
		request := httptest.NewRequest("POST", "/api/v1/connections/"+name+"/probe",
			strings.NewReader("{}"))
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	// 未登记：404 + 原样文案（`GetRemote` 的人话错误）。
	out := probe("nope")
	if out.Code != 404 || !strings.Contains(out.Body.String(), "没有这个连接：nope") {
		t.Fatalf("未登记应当 404：%d %s", out.Code, out.Body.String())
	}
	// 登记一台（不出网、不起进程：agent 认证 + 假 host）。
	create := httptest.NewRequest("POST", "/api/v1/connections", strings.NewReader(
		`{"name":"box","host":"example.invalid","user":"root"}`))
	create.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, create)
	if recorder.Code != 200 {
		t.Fatalf("登记失败：%d %s", recorder.Code, recorder.Body.String())
	}
	out = probe("box")
	if out.Code != 200 {
		t.Fatalf("闸门关着的探测应当 200（如实回报未执行）：%d %s", out.Code, out.Body.String())
	}
	body := out.Body.String()
	for _, want := range []string{
		`"reachable":false`, "未执行（闸门未开：DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1）",
		`"gate_closed":"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"`, `"host_key":""`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("闸门关着的探测结论里少了 %s：%s", want, body)
		}
	}
	if ran != 0 {
		t.Errorf("闸门关着却起了 %d 次子进程", ran)
	}
}

// connectionsDepsForProbeTest 造一份只指向**临时目录**的 connections 装配（真实现 + 空登记表）。
func connectionsDepsForProbeTest(t *testing.T, home string) connections.Deps {
	t.Helper()
	deps := connections.System()
	deps.AppDir = func() string { return filepath.Join(home, "deployfix-home") }
	deps.Environ = func() map[string]string { return map[string]string{} }
	deps.Keychain = recordingKeychain{}
	return deps
}

// TestConnectionsWiringRequireNamesMissingHooks：`Require()` 缺一个就点名 panic。
func TestConnectionsWiringRequireNamesMissingHooks(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("缺注入点时 Require() 必须 panic（缺 Run 就可能绕过闸门真连远端）")
		}
		text, _ := recovered.(string)
		if !strings.Contains(text, "Run") || !strings.Contains(text, "GateEnv") {
			t.Errorf("panic 文案要**点名**缺哪几个：%v", recovered)
		}
	}()
	(&httpapi.ConnectionsWiring{ImportPrivateKey: func(string, string) (string, error) { return "", nil },
		StoreSecret: func(string, string) bool { return true }, Deps: connections.System()}).Require()
}

// TestGateConstantsMatchOtherPackages：闸门**同名**（同一道闸门只许有一个名字，§10.4 第 119 条）。
func TestGateConstantsMatchOtherPackages(t *testing.T) {
	if httpapi.ConnectionsSubprocessGate != selfcheck.EnvAllowSubprocess {
		t.Errorf("探针的子进程闸门必须与 selfcheck（以及 intake / compose / tools / verify / deps）"+
			"**逐字节同名**：%q != %q", httpapi.ConnectionsSubprocessGate, selfcheck.EnvAllowSubprocess)
	}
}
