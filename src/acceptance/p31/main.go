// 命令：p31 —— P3 第一块（SSE 三条活流 + 已迁模块的 HTTP 接线）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（生产装配接没接上、帧在 Windows 上是不是同一批字节、
// 登记表落在哪个目录、闸门关着时活流会不会偷偷去跑真东西）—— 那部分只能在真机上验。
//
// 这个程序做八件事（**全程零出网、零子进程、零起容器、零写用户目录**：
// 子进程原语是"闸门关着"的那一个，登记表 / 会话库 / 配置全在 `os.MkdirTemp` 造的临时目录里，
// HTTP 面走 `httptest`（**不监听端口**））：
//
//	① 装配：`SystemConnections()` 的 5 个注入点 + `Require()` + "钩子为 nil → 404"的账本；
//	② 闸门常量与 `GateAudit` 的措辞（三道闸门逐个点名环境变量）；
//	③ **SSE 帧序列与已提交金标逐条对账**（8 条 `sse_*`：帧字节 / `Last-Event-ID` 补发 /
//	   `?after=` 补发 / `seq=0` 不参与过滤 / `_remote_done` 收尾 / 空队列零帧）；
//	④ v1 鉴权：无 token 401、`?token=` 同权、错 token 401、`/health` 免鉴权、
//	   **遗留路径（`/api/sessions/*`、`/api/selfcheck/*`）本来就不过中间件**；
//	⑤ 连接写接口**真机闭环**（create → list → patch → delete）+ 探针两档
//	   （未登记 404 / 闸门关着 200 + `reachable=false` + 点名环境变量）；
//	⑥ 会话四条 / 已部署详情 / SSE 未命中形状 / 诊断包的响应形状与文案
//	   （含 `config.redacted.toml` 的明文 key 反查）；
//	⑦ **落痕哨兵**：闸门审计 + 探针之后 `selfcheck` 的子进程 / 出网 / 写盘计数恒 0；
//	⑧ 掩码自查：已提交的 http 金标里没有这台机器的 home，且 `<HOME>`/`<TMP>` 掩码真的被用过。
package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/config"
	"deployfix/src/internal/connections"
	"deployfix/src/internal/deployed"
	"deployfix/src/internal/diag"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/secrets"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/store"
)

var failures []string

func check(name string, ok bool, detail string) {
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	httpDir := filepath.Join(root, "src", "testdata", "golden", "http")
	cases := loadObject(filepath.Join(httpDir, "cases.json"))
	expected := loadObject(filepath.Join(httpDir, "expected.json"))
	tmp, err := os.MkdirTemp("", "df-p31-")
	if err != nil {
		fmt.Println("FAIL  建临时目录:", err)
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	fmt.Printf("平台：%s/%s\n金标：%s\n临时目录：%s\n", runtime.GOOS, runtime.GOARCH, httpDir, tmp)
	checkAssembly()
	checkGateAudit()
	h := newHarness(tmp)
	checkSSEFrames(cases, expected, h)
	checkAuth(h)
	checkConnectionsRoundTrip(h)
	checkShapesAndTexts(h)
	checkSentinels()
	checkMasking(httpDir, expected)
	_ = h.sessions.Close()

	if len(failures) > 0 {
		fmt.Printf("\nACCEPT_RESULT=FAIL（%d 项）: %s\n", len(failures), strings.Join(failures, " / "))
		os.Exit(1)
	}
	fmt.Println("\nACCEPT_RESULT=PASS")
}

// ── ① 装配 ─────────────────────────────────────────────────────────────────────

func checkAssembly() {
	wiring := httpapi.SystemConnections(connections.System(), func(string) string { return "" })
	check("①.1 SystemConnections() 不 panic 且注入点齐", wiring != nil, "返回 nil")
	check("①.2 ConnectionsInjectionPointCount() == 5",
		httpapi.ConnectionsInjectionPointCount() == 5,
		fmt.Sprint(httpapi.ConnectionsInjectionPointCount()))
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_ = (&httpapi.ConnectionsWiring{}).Require()
	}()
	check("①.3 空 ConnectionsWiring 的 Require() 点名 panic", panicked, "没有 panic")
	handler := httpapi.New(httpapi.Deps{Version: "0.0.0-accept",
		Token: func() string { return "tok" }}).Handler()
	for _, row := range []struct{ method, path string }{
		{"GET", "/api/sessions/s1/events"}, {"GET", "/api/selfcheck/j1/events"},
		{"GET", "/api/v1/remote/sessions/r1/events"}, {"GET", "/api/v1/diagnostics"},
		{"GET", "/api/v1/deployed/x"}, {"GET", "/api/sessions/s1"},
		{"GET", "/api/sessions/s1/transcript"}, {"POST", "/api/v1/connections"},
	} {
		recorder := serve(handler, row.method, row.path, "", "tok", "{}")
		code, body := recorder.Code, recorder.Body.String()
		check("①.4 钩子为 nil → "+row.method+" "+row.path+" 404",
			code == 404 && strings.Contains(body, `"detail":"Not Found"`),
			fmt.Sprintf("%d %s", code, truncate(body, 120)))
	}
}

// ── ② 闸门 ─────────────────────────────────────────────────────────────────────

func checkGateAudit() {
	check("②.1 探针的子进程闸门与 selfcheck 逐字同名",
		httpapi.ConnectionsSubprocessGate == selfcheck.EnvAllowSubprocess,
		httpapi.ConnectionsSubprocessGate+" != "+selfcheck.EnvAllowSubprocess)
	notes := []string{}
	closed := httpapi.GateAudit(func(string) string { return "" },
		func(message string) { notes = append(notes, message) },
		httpapi.GateSpec{Env: selfcheck.EnvAllowSubprocess, What: "环境自检"},
		httpapi.GateSpec{Env: selfcheck.EnvAllowNetwork, What: "本地模型探测"},
		httpapi.GateSpec{Env: selfcheck.EnvAllowWrite, What: "自动修复写盘"})
	check("②.2 闸门关着 → 三道各一帧「未执行」", len(closed) == 3 && len(notes) == 3,
		fmt.Sprintf("closed=%v notes=%v", closed, notes))
	want := "环境自检未执行（闸门未开：" + selfcheck.EnvAllowSubprocess + "=1）"
	check("②.3 措辞点名环境变量", len(notes) > 0 && notes[0] == want, fmt.Sprint(notes))
	open := httpapi.GateAudit(func(string) string { return "1" }, func(string) {},
		httpapi.GateSpec{Env: selfcheck.EnvAllowSubprocess, What: "环境自检"})
	check("②.4 闸门开着 → 零帧", len(open) == 0, fmt.Sprint(open))
}

// ── 共用夹具 ───────────────────────────────────────────────────────────────────

type harness struct {
	tmp      string
	wiring   *httpapi.ConnectionsWiring
	jobs     *httpapi.ProgressJobs
	sessions *store.Store
	queues   map[string]*httpapi.EventQueue
	remotes  map[string]*httpapi.RemoteStream
}

type inertKeychain struct{}

func (inertKeychain) Backend() secrets.Backend               { return secrets.Backend{} }
func (inertKeychain) GetRef(string) (string, bool)           { return "", false }
func (inertKeychain) SetSecret(string, string, string) error { return nil }
func (inertKeychain) PurgeRef(string) bool                   { return false }

func newHarness(tmp string) *harness {
	cxDeps := connections.System()
	cxDeps.AppDir = func() string { return filepath.Join(tmp, "home") }
	cxDeps.Environ = func() map[string]string { return map[string]string{} }
	cxDeps.Keychain = inertKeychain{}
	sessions, err := store.Open(filepath.Join(tmp, "sessions.db"))
	if err != nil {
		fmt.Println("FAIL  开会话库:", err)
		os.Exit(1)
	}
	return &harness{tmp: tmp,
		wiring:   httpapi.SystemConnections(cxDeps, func(string) string { return "" }),
		jobs:     httpapi.NewProgressJobs(nil, 0),
		sessions: sessions,
		queues:   map[string]*httpapi.EventQueue{},
		remotes:  map[string]*httpapi.RemoteStream{}}
}

// handler 造一个接**全部 P3 第一块钩子**的 HTTP 面（httptest，**不监听端口**）。
func (h *harness) handler() http.Handler {
	configPath := filepath.Join(h.tmp, "config.toml")
	// 一份带假 key 的配置：诊断包的 `config.redacted.toml` 才有东西可脱敏。
	if err := os.WriteFile(configPath,
		[]byte("[llm]\napi_key = \"sk-accept-0123456789abcdef\"\n"), 0o600); err != nil {
		fmt.Println("FAIL  写临时配置:", err)
		os.Exit(1)
	}
	loadConfig := func() map[string]any {
		cfg, err := config.LoadConfig(configPath)
		if err != nil {
			return map[string]any{}
		}
		return cfg
	}
	diagDeps := diag.System()
	diagDeps.Environ = func() map[string]string { return map[string]string{} }
	diagDeps.AppDir = func() string { return filepath.Join(h.tmp, "home") }
	diagDeps.ConfigPath = func() string { return configPath }
	diagDeps.Version = "0.0.0-accept"
	diagDeps.LoadConfig = loadConfig
	diagDeps.EngineLogPath = func() string { return filepath.Join(h.tmp, "engine.log") }
	diagDeps.BuildCaps = func(cfg map[string]any) (any, error) { return pyjson.NewObject(), nil }
	diagDeps.ListToolchains = func(map[string]any) (any, error) { return []any{}, nil }
	diagDeps.ListSessions = func(int) (any, error) { return []any{}, nil }
	deployedEnv := deployed.SystemEnv(filepath.Join(h.tmp, "home"))
	return httpapi.New(httpapi.Deps{
		Version:     "0.0.0-accept",
		Token:       func() string { return "tok" },
		GateEnv:     func(string) string { return "" },
		Connections: h.wiring,
		// `GET /api/v1/connections` 与写接口共用**同一张**登记表（写-读闭环）。
		ListRemotes: func() ([]map[string]any, error) {
			return h.wiring.Deps.ListRemotes(connections.Options{})
		},
		Diagnostics: func(withSelfcheck bool, sessions int, anonymize bool) (*diag.Bundle, error) {
			return diagDeps.Collect(diag.CollectOptions{Config: nil, WithSelfcheck: withSelfcheck,
				Sessions: sessions, Anonymize: anonymize}), nil
		},
		DeployedDetail: func(itemID string) (map[string]any, bool) { return deployedEnv.Detail(itemID) },
		Sessions:       h.sessions,
		SessionFiles:   func(sessionID string) string { return filepath.Join(h.tmp, "sessions", sessionID) },
		LiveSession:    func(string) (any, bool) { return nil, false },
		SessionFacts:   func(string) (any, bool) { return nil, false },
		// `SessionPending`（P3 第一块之后的注入点）：**生产装配填了它**（`internal/httpapi`
		// 里 `System`-那一路的缺省是"没有未决询问"），填了才会注册
		// `GET /api/sessions/{id}/pending` 那条路由。本夹具原来漏了这一格 ⇒ 路由**没注册**
		// ⇒ ⑥.2 拿到的是 mux 的兜底 404「Not Found」（而不是那条端点的「会话不存在」）。
		// 这是"验收自己造的第二份注入点清单过期了"，不是代码缺陷 —— 与 `acceptance/32` ①.1 同源。
		SessionPending: func(string) (any, bool) { return nil, false },
		SessionEvents: func(sessionID string) (*httpapi.EventQueue, bool) {
			queue, ok := h.queues[sessionID]
			return queue, ok
		},
		SelfcheckJobs: h.jobs,
		RemoteEvents: func(bridgeID string) (*httpapi.RemoteStream, bool) {
			stream, ok := h.remotes[bridgeID]
			return stream, ok
		},
	}).Handler()
}

// ── ③ SSE 帧序列对账 ───────────────────────────────────────────────────────────

func checkSSEFrames(cases, expected *pyjson.Object, h *harness) {
	// 事件从**基础用例的帧**还原（type + payload，seq 由队列自增）——
	// 这样验收程序不必再抄一份种子数据（抄了就会与 regen 漂移）。
	queueFor := func(frames []string) *httpapi.EventQueue {
		queue := httpapi.NewEventQueue()
		for _, frame := range frames {
			event := frameEvent(frame)
			queue.Push(golden.Str(event, "type"), golden.Obj(golden.Value(event, "payload")))
		}
		queue.Close()
		return queue
	}
	remoteFor := func(frames []string) *httpapi.RemoteStream {
		stream := httpapi.NewRemoteStream()
		for index, frame := range frames {
			if index == len(frames)-1 {
				break // 最后一帧是 `_remote_done`（由 Close 决定，不是推出来的）
			}
			stream.Push(frameEvent(frame))
		}
		stream.Close(nil, "", nil)
		return stream
	}
	h.queues["sse0001"] = queueFor(framesOf(expected, "sse_session_events"))
	h.queues["sse0002"] = httpapi.NewEventQueue()
	h.queues["sse0002"].Close()
	h.jobs.Adopt("ssejob0001", queueFor(framesOf(expected, "sse_job_events")))
	h.remotes["sserem0001"] = remoteFor(framesOf(expected, "sse_remote_events"))

	handler := h.handler()
	for _, raw := range golden.Arr(cases, "requests") {
		request := golden.Obj(raw)
		id := golden.Str(request, "id")
		if !strings.HasPrefix(id, "sse_") {
			continue
		}
		path := golden.Str(request, "path")
		lastEventID := ""
		if headers := golden.Obj(golden.Value(request, "headers")); headers != nil {
			lastEventID = golden.Str(headers, "Last-Event-ID")
		}
		recorder := serve(handler, "GET", path, lastEventID, "tok")
		got := splitFrames(recorder.Body.String())
		want := framesOf(expected, id)
		check("③ "+id+" 帧序列与金标逐条一致",
			strings.Join(got, "\n") == strings.Join(want, "\n"),
			fmt.Sprintf("got %d 帧 %v / want %d 帧 %v", len(got), got, len(want), want))
		check("③ "+id+" Content-Type = text/event-stream; charset=utf-8",
			recorder.Header().Get("Content-Type") == "text/event-stream; charset=utf-8",
			recorder.Header().Get("Content-Type"))
	}
}

// ── ④ 鉴权 ─────────────────────────────────────────────────────────────────────

func checkAuth(h *harness) {
	handler := h.handler()
	for _, row := range []struct {
		name, path string
		want       int
	}{
		{"④.1 v1 活流无 token → 401", "/api/v1/remote/sessions/sserem0001/events", 401},
		{"④.2 v1 活流错 token → 401", "/api/v1/remote/sessions/sserem0001/events?token=nope", 401},
		{"④.3 `?token=` 与请求头同权 → 200", "/api/v1/remote/sessions/sserem0001/events?token=tok", 200},
		{"④.4 `/health` 结尾免鉴权 → 200", "/api/v1/health", 200},
		{"④.5 遗留路径 `/api/selfcheck/*` 不过中间件 → 200", "/api/selfcheck/ssejob0001/events", 200},
		{"④.6 遗留路径 `/api/sessions/*` 不过中间件 → 200", "/api/sessions/sse0001/events", 200},
	} {
		recorder := serve(handler, "GET", row.path, "", "")
		check(row.name, recorder.Code == row.want,
			fmt.Sprintf("got %d want %d", recorder.Code, row.want))
	}
}

// ── ⑤ 连接写接口真机闭环 ───────────────────────────────────────────────────────

func checkConnectionsRoundTrip(h *harness) {
	handler := h.handler()
	post := func(path, body string) (int, string) {
		recorder := serve(handler, "POST", path, "", "tok", body)
		return recorder.Code, recorder.Body.String()
	}
	get := func(path string) (int, string) {
		recorder := serve(handler, "GET", path, "", "tok")
		return recorder.Code, recorder.Body.String()
	}
	code, body := post("/api/v1/connections", `{"name":"box","host":"example.invalid","user":"root"}`)
	check("⑤.1 create 登记成功 + auth=agent",
		code == 200 && strings.Contains(body, `"auth":"agent"`) &&
			strings.Contains(body, `"name":"box"`),
		fmt.Sprintf("%d %s", code, truncate(body, 220)))
	registry := filepath.Join(h.tmp, "home", "remotes.json")
	if _, err := os.Stat(registry); err != nil {
		check("⑤.2 登记表落在注入的数据目录", false, registry+": "+err.Error())
	} else {
		check("⑤.2 登记表落在注入的数据目录", true, "")
	}
	code, body = get("/api/v1/connections")
	check("⑤.3 写-读闭环（列表里就是刚登记那台）",
		code == 200 && strings.Contains(body, `"name":"box"`), truncate(body, 160))
	recorder := serve(handler, "PATCH", "/api/v1/connections/box", "", "tok", `{"port":2222}`)
	body = recorder.Body.String()
	check("⑤.4 patch 改端口 + 那句「地址变了…重新测试连接」",
		recorder.Code == 200 && strings.Contains(body, `"port":2222`) &&
			strings.Contains(body, "重新「测试连接」"),
		fmt.Sprintf("%d %s", recorder.Code, truncate(body, 220)))
	recorder = serve(handler, "DELETE", "/api/v1/connections/box", "", "tok")
	body = recorder.Body.String()
	check("⑤.5 delete → 空登记表",
		recorder.Code == 200 && strings.Contains(body, `"connections":[]`), truncate(body, 160))
	code, body = post("/api/v1/connections/nope/probe", "{}")
	check("⑤.6 未登记的探针 → 404 + 原样文案",
		code == 404 && strings.Contains(body, "没有这个连接：nope"), truncate(body, 220))
	post("/api/v1/connections", `{"name":"box","host":"example.invalid","user":"root"}`)
	code, body = post("/api/v1/connections/box/probe", "{}")
	check("⑤.7 闸门关着的探针 → 200 + reachable=false + 点名环境变量",
		code == 200 && strings.Contains(body, `"reachable":false`) &&
			strings.Contains(body, "未执行（闸门未开："+httpapi.ConnectionsSubprocessGate+"=1）"),
		fmt.Sprintf("%d %s", code, truncate(body, 260)))
	code, _ = post("/api/v1/connections", "{oops")
	check("⑤.8 坏 JSON → 422（FastAPI 的 json_invalid 那一族）", code == 422,
		fmt.Sprintf("got %d", code))
}

// ── ⑥ 形状与文案 ───────────────────────────────────────────────────────────────

func checkShapesAndTexts(h *harness) {
	handler := h.handler()
	for _, row := range []struct{ name, path, want string }{
		{"⑥.1 会话详情 404", "/api/sessions/deadbeef0000", `"detail":"会话不存在"`},
		{"⑥.2 会话待决 404", "/api/sessions/deadbeef0000/pending", `"detail":"会话不存在"`},
		{"⑥.3 回放轨迹 404", "/api/sessions/deadbeef0000/transcript", `"detail":"无回放轨迹"`},
		{"⑥.4 工具输出 404", "/api/sessions/deadbeef0000/tool-output/0", "只有命令类工具会落盘全文"},
		{"⑥.5 SSE 未命中（会话）", "/api/sessions/deadbeef0000/events", `"detail":"会话不存在"`},
		{"⑥.6 SSE 未命中（自检）", "/api/selfcheck/nope0000/events", `"detail":"自检任务不存在"`},
		{"⑥.7 SSE 未命中（远端）", "/api/v1/remote/sessions/nope0000/events", "没有这个远端会话：nope0000"},
		{"⑥.8 已部署详情 404", "/api/v1/deployed/nope", "没有这个项目：nope"},
	} {
		recorder := serve(handler, "GET", row.path, "", "tok")
		body := recorder.Body.String()
		check(row.name, recorder.Code == 404 && strings.Contains(body, row.want),
			fmt.Sprintf("%d %s", recorder.Code, truncate(body, 200)))
	}
	recorder := serve(handler, "GET", "/api/v1/diagnostics", "", "tok")
	body := recorder.Body.String()
	check("⑥.9 诊断包信封三键（meta/missing/files）",
		recorder.Code == 200 && strings.Contains(body, `"meta"`) &&
			strings.Contains(body, `"missing"`) && strings.Contains(body, `"files"`),
		fmt.Sprintf("%d %s", recorder.Code, truncate(body, 140)))
	check("⑥.10 诊断包里有 config.redacted.toml（脱敏配置文件）",
		strings.Contains(body, "config.redacted.toml"), "")
	check("⑥.11 诊断包里没有明文 API key（sk- 零命中）", !strings.Contains(body, "sk-"), "")
}

// ── ⑦ 落痕哨兵 ─────────────────────────────────────────────────────────────────

func checkSentinels() {
	check("⑦.1 闸门审计 + 探针之后：子进程计数为 0", selfcheck.ExternalCalls() == 0,
		fmt.Sprint(selfcheck.ExternalCalls()))
	check("⑦.2 出网计数为 0", selfcheck.NetworkCalls() == 0, fmt.Sprint(selfcheck.NetworkCalls()))
	check("⑦.3 写盘计数为 0", selfcheck.WriteCalls() == 0, fmt.Sprint(selfcheck.WriteCalls()))
}

// ── ⑧ 掩码自查 ─────────────────────────────────────────────────────────────────

func checkMasking(httpDir string, expected *pyjson.Object) {
	raw, err := os.ReadFile(filepath.Join(httpDir, "expected.json"))
	if err != nil {
		check("⑧.1 读 expected.json", false, err.Error())
		return
	}
	home, _ := os.UserHomeDir()
	text := string(raw)
	check("⑧.1 已提交金标里没有这台机器的 home",
		home == "" || home == "/" || !strings.Contains(text, home), home)
	check("⑧.2 已提交金标里有 `<HOME>` / `<TMP>` 掩码（掩码真被用过）",
		strings.Contains(text, "<HOME>") || strings.Contains(text, "<TMP>"), "")
	frames := framesOf(expected, "sse_remote_events")
	check("⑧.3 `_remote_done` 收尾帧没有 `id:` 行",
		len(frames) > 0 && !strings.HasPrefix(frames[len(frames)-1], "id: "), fmt.Sprint(frames))
	check("⑧.4 已提交金标里有 8 条 SSE 用例",
		countSSECases(expected) == 8, fmt.Sprint(countSSECases(expected)))
}

// ── 小工具 ─────────────────────────────────────────────────────────────────────

func loadObject(path string) *pyjson.Object {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标:", path, err)
		os.Exit(1)
	}
	object, err := pyjson.DecodeObject(raw)
	if err != nil {
		fmt.Println("FAIL  解析金标:", path, err)
		os.Exit(1)
	}
	return object
}

func framesOf(expected *pyjson.Object, id string) []string {
	response := golden.Obj(golden.Value(golden.Obj(golden.Value(expected, "responses")), id))
	return goldenStrings(golden.Arr(response, "frames"))
}

func countSSECases(expected *pyjson.Object) int {
	responses := golden.Obj(golden.Value(expected, "responses"))
	count := 0
	for _, field := range responses.Fields() {
		if !strings.HasPrefix(field.Key, "sse_") {
			continue
		}
		if golden.Str(golden.Obj(field.Value), "body_kind") == "sse" {
			count++
		}
	}
	return count
}

func goldenStrings(values []any) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if text, ok := value.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// frameEvent 把一帧还原成事件对象（`data: ` 之后那段 JSON）。
func frameEvent(frame string) *pyjson.Object {
	index := strings.Index(frame, "data: ")
	if index < 0 {
		return pyjson.NewObject()
	}
	object, err := pyjson.DecodeObject([]byte(frame[index+len("data: "):]))
	if err != nil {
		return pyjson.NewObject()
	}
	return object
}

func splitFrames(body string) []string {
	out := []string{}
	for _, frame := range strings.Split(body, "\n\n") {
		if frame != "" {
			out = append(out, frame)
		}
	}
	return out
}

func serve(handler http.Handler, method, path, lastEventID, token string,
	body ...string) *httptest.ResponseRecorder {
	payload := ""
	if len(body) > 0 {
		payload = body[0]
	}
	request := httptest.NewRequest(method, path, strings.NewReader(payload))
	if token != "" {
		request.Header.Set("X-DeployFix-Token", token)
	}
	if lastEventID != "" {
		request.Header.Set("Last-Event-ID", lastEventID)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}
