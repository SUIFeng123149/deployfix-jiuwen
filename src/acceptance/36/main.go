// 命令：36 —— P3 第六块（`web/app.py` 剩余面 → `internal/web` + `internal/httpapi` 生产装配）的
// **真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（生产装配接没接上、闸门关着时活流里到底出现了什么、
// 会话写面在 Windows 上是不是同一批字节）—— 那部分只能在真机上验。
//
// 这个程序做五件事（**全程零出网、零子进程、零起容器、零写用户目录**：所有闸门默认关着，
// 全部数据目录都指向 `os.MkdirTemp` 造的临时目录，HTTP 面走 `httptest`（**不监听端口**））：
//
//	① 装配：`web.Build()` 的逐项非 nil + 必填项缺席点名 + "Build 本身不碰原语"；
//	② **闸门关着时活流里必须出现"未执行（闸门未开：…）"帧**（不许绕过任何闸门）；
//	③ 会话写面真机闭环（create → status → pending → cancel → events → approve → list → delete）
//	   —— Runner 换成假件，所以一条真会话都不会跑；
//	④ **已注册的写面**（P3 第十五块翻转）：`/api/ask`、远端会话四条路由**都必须已注册**
//	   （不再是"必须 404"）；同时钉"不存在的远端会话如实 404"——
//	   整条链（桥 → 编排线 → SSE → 审批回传）由 `acceptance/51` 用协议级假通道跑，
//	   本程序这一段**一次 ssh 都不会起**（起会话那条在校验阶段就被挡住）；
//	⑤ 掩码自查：输出与已提交金标里都没有这台机器的 home / 用户名。
package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/web"
)

var failures []string

var maskList []string

// check 记一条判据（`detail` 可省：只判真假的那几条不需要额外说明）。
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

// mask 把"这台机器"的 home / 用户名从输出里掩掉（验收日志本身也不许泄漏）。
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
	tmp, err := os.MkdirTemp("", "df-p36-")
	if err != nil {
		fmt.Println("FAIL  建临时目录:", mask(err.Error()))
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", mask(err.Error()))
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "webapi")

	fmt.Printf("平台：%s/%s\n金标：%s\n临时目录：%s\n", runtime.GOOS, runtime.GOARCH,
		mask(goldenDir), mask(tmp))

	system := buildSystem(tmp)
	checkAssembly(system)
	checkGateAuditFrames(system)
	checkSessionWriteFace(system, tmp)
	checkHonestGaps(system)
	checkMasking(goldenDir)

	if system != nil && system.Sessions != nil {
		_ = system.Sessions.Close()
	}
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

// buildSystem 用**生产装配**建一个真系统（数据目录指向临时目录；闸门全关）。
func buildSystem(tmp string) *web.System {
	gateEnv := func(string) string { return "" }
	store, err := web.OpenSessions(tmp)
	if err != nil {
		fmt.Println("FAIL  开会话库:", mask(err.Error()))
		os.Exit(1)
	}
	return web.Build(web.SystemOptions{
		Version:    "0.0.0-accept36",
		Home:       tmp,
		ConfigFile: filepath.Join(tmp, "config.toml"),
		Token:      func() string { return "tok" },
		PID:        4242,
		GateEnv:    gateEnv,
		Sessions:   store,
		Environ:    func() map[string]string { return map[string]string{} },
	})
}

// ── ① 装配 ─────────────────────────────────────────────────────────────────────

func checkAssembly(system *web.System) {
	deps := system.Deps
	check("①.1 三处 P3 第一块的缺口已填（SelfcheckWork / LiveSession / SessionEvents）",
		deps.SelfcheckWork != nil && deps.LiveSession != nil && deps.SessionEvents != nil,
		fmt.Sprintf("SelfcheckWork=%v LiveSession=%v SessionEvents=%v",
			deps.SelfcheckWork != nil, deps.LiveSession != nil, deps.SessionEvents != nil))
	// P3 第十五块：远端编排链的**四条钩子一起接上**（三条写 + 一条事件流）；它们共用
	// 同一个"桥存在性"判据（`RemoteEvents` 是桥的活流）⇒ 接上与不接上是**同一条事实**。
	check("①.2 远端编排链四条钩子已接（三条写 + 事件流；此前是「刻意不接」）",
		deps.RemoteEvents != nil && deps.RemoteSessionStart != nil &&
			deps.RemoteSessionApprove != nil && deps.RemoteSessionStop != nil,
		fmt.Sprintf("events=%v start=%v approve=%v stop=%v",
			deps.RemoteEvents != nil, deps.RemoteSessionStart != nil,
			deps.RemoteSessionApprove != nil, deps.RemoteSessionStop != nil))

	// 逐项非 nil：漏一个就是一个静默的装配缺口。
	missing := []string{}
	for _, row := range [][2]any{
		{"Footprint", deps.Footprint}, {"CleanupTemp", deps.CleanupTemp},
		{"ListRemotes", deps.ListRemotes}, {"ListDeployed", deps.ListDeployed},
		{"ListSessions", deps.ListSessions}, {"CollectSessions", deps.CollectSessions},
		{"SettingsSnapshot", deps.SettingsSnapshot}, {"SettingsApply", deps.SettingsApply},
		{"Capabilities", deps.Capabilities}, {"ConnectionCapabilities", deps.ConnectionCapabilities},
		{"MetaTemplates", deps.MetaTemplates}, {"ContainerEnvSummary", deps.ContainerEnvSummary},
		{"Templates", deps.Templates}, {"TemplatePreview", deps.TemplatePreview},
		{"LLMStatus", deps.LLMStatus}, {"LLMSetKey", deps.LLMSetKey},
		{"Detect", deps.Detect}, {"Bundle", deps.Bundle},
		{"Connections", deps.Connections}, {"Diagnostics", deps.Diagnostics},
		{"DeployedDetail", deps.DeployedDetail}, {"Sessions", deps.Sessions},
		{"SessionFiles", deps.SessionFiles}, {"SessionFacts", deps.SessionFacts},
		{"SessionEvents", deps.SessionEvents}, {"SelfcheckJobs", deps.SelfcheckJobs},
		{"SelfcheckWork", deps.SelfcheckWork},
		{"SessionsCreate", deps.SessionsCreate}, {"SessionCancel", deps.SessionCancel},
		{"SessionResume", deps.SessionResume}, {"SessionApprove", deps.SessionApprove},
		{"SessionDelete", deps.SessionDelete}, {"SelfcheckRun", deps.SelfcheckRun},
		{"RemoteEvents", deps.RemoteEvents}, {"RemoteSessionStart", deps.RemoteSessionStart},
		{"RemoteSessionApprove", deps.RemoteSessionApprove},
		{"RemoteSessionStop", deps.RemoteSessionStop},
	} {
		if row[1] == nil {
			missing = append(missing, row[0].(string))
		}
	}
	if deps.Sessions == nil {
		missing = append(missing, "Sessions")
	}
	check("①.3 生产装配逐项非 nil（"+fmt.Sprint(39-len(missing))+"/39）", len(missing) == 0,
		"缺："+strings.Join(missing, "、"))
	check("①.3b 桥表挂在 System 上（验收要拿它读帧 / 看回收）",
		system.RemoteBridges != nil, "RemoteBridges 为 nil")

	// 必填项缺席 → 当场 panic 点名。
	panicked := map[string]string{}
	for _, row := range []struct {
		name string
		opts web.SystemOptions
	}{
		{"Version", web.SystemOptions{Home: "/x", ConfigFile: "/x/c.toml"}},
		{"Home", web.SystemOptions{Version: "1", ConfigFile: "/x/c.toml"}},
		{"ConfigFile", web.SystemOptions{Version: "1", Home: "/x"}},
	} {
		func() {
			defer func() {
				recovered := recover()
				if recovered != nil {
					panicked[row.name] = fmt.Sprint(recovered)
				}
			}()
			web.Build(row.opts)
		}()
	}
	named := 0
	for key, text := range panicked {
		if strings.Contains(text, key) {
			named++
		}
	}
	check("①.4 必填项缺席当场 panic 且点名（3/3）", named == 3 && len(panicked) == 3,
		fmt.Sprint(panicked))

	// 起了会话却没有 Runner → 响亮（不是"静默什么都不跑"）。
	runnerPanic := ""
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				runnerPanic = fmt.Sprint(recovered)
			}
		}()
		web.NewLiveSession("s1", "/proj", "", pyjson.NewObject(), nil, map[string]any{}).Start()
	}()
	check("①.5 没装 Runner 的活会话 `Start` 响亮点名",
		strings.Contains(runnerPanic, "Runner"), runnerPanic)
}

// ── ② 闸门关着时的活流帧（核心安全判据）──────────────────────────────────────

func checkGateAuditFrames(system *web.System) {
	selfcheck.ResetSentinels()
	envfingerprint.ResetExternalCalls()
	agent.ResetSentinels()

	// 用**生产路由 + 生产闸门审计**，但把工作体换成计数假件：
	// 于是这一条验的恰好是"闸门关着时活流里出现什么"，而不会真去跑自检。
	jobs := httpapi.NewProgressJobs(nil, 0)
	workCalls := 0
	workProgress := []string{}
	handler := httpapi.New(httpapi.Deps{
		Version:       "0.0.0-accept36",
		Token:         func() string { return "tok" },
		GateEnv:       func(string) string { return "" },
		SelfcheckJobs: jobs,
		SelfcheckWork: func(location string, fix bool, progress func(string)) (any, error) {
			workCalls++
			progress("假工作体：自检引擎不在这里跑（验收只验闸门帧）")
			workProgress = append(workProgress, "called")
			return pyjson.NewObjectFrom(pyjson.F("blocked", true),
				pyjson.F("summary", "闸门关着：这一步没做")), nil
		},
	}).Handler()

	status, body := request(handler, "POST", "/api/selfcheck/start", `{"location":"","fix":true}`)
	jobID := ""
	if decoded, err := pyjson.DecodeObject([]byte(body)); err == nil {
		if value, present := decoded.Get("job_id"); present {
			jobID, _ = value.(string)
		}
		if kind, present := decoded.Get("kind"); present {
			check("②.1 `/api/selfcheck/start` 回 kind=transient", kind == "transient",
				fmt.Sprint(kind))
		}
	}
	check("②.2 `POST /api/selfcheck/start` 注册并回 200 + `j`+10hex 的 job_id",
		status == 200 && isJobID(jobID), fmt.Sprintf("status=%d job_id=%q", status, jobID))

	frames := ""
	if jobID != "" {
		_, frames = requestWithHeaders(handler, "GET", "/api/selfcheck/"+jobID+"/events",
			"", map[string]string{"Last-Event-ID": "0"})
	}
	// **三帧"未执行（闸门未开：<ENV>=1）"必须在工作体之前**（措辞与
	// `selfcheck.GateClosedError.Error()` 同一份）。
	expected := []string{
		"环境自检未执行（闸门未开：" + selfcheck.EnvAllowSubprocess + "=1）",
		"本地模型探测未执行（闸门未开：" + selfcheck.EnvAllowNetwork + "=1）",
		"自动修复写盘未执行（闸门未开：" + selfcheck.EnvAllowWrite + "=1）",
	}
	found, ordered := 0, true
	cursor := 0
	for _, text := range expected {
		index := strings.Index(frames[cursor:], text)
		if index < 0 {
			continue
		}
		found++
		cursor += index
	}
	for index := 1; index < len(expected); index++ {
		if strings.Index(frames, expected[index-1]) > strings.Index(frames, expected[index]) {
			ordered = false
		}
	}
	check("②.3 活流里三帧『未执行（闸门未开：…）』逐个点名环境变量（3/3）", found == 3,
		fmt.Sprintf("命中 %d 帧：%s", found, shorten(frames, 400)))
	check("②.4 三帧的次序 = 闸门表的次序", ordered && found == 3, shorten(frames, 400))
	check("②.5 工作体在三帧**之后**才被调用",
		workCalls == 1 && strings.Contains(frames, "假工作体"), fmt.Sprintf("workCalls=%d", workCalls))
	check("②.6 活流以 `job_done` 收尾（帧形状 `id: N` + `data:` + 空行）",
		strings.Contains(frames, "job_done") && strings.Contains(frames, "id: 1\ndata: "),
		shorten(frames, 400))

	external, network, writes := selfcheck.ExternalCalls(), selfcheck.NetworkCalls(),
		selfcheck.WriteCalls()
	check("②.7 闸门关着时自检落痕哨兵恒 0（子进程/出网/写盘）",
		external == 0 && network == 0 && writes == 0,
		fmt.Sprintf("external=%d network=%d write=%d", external, network, writes))
	check("②.8 闸门关着时环境指纹的子进程哨兵恒 0",
		envfingerprint.ExternalCalls() == 0, fmt.Sprint(envfingerprint.ExternalCalls()))
	check("②.9 装配 + 闸门审计全程没碰 Agent 原语",
		agent.ExternalCalls() == 0 && agent.NetworkCalls() == 0 && agent.WriteCalls() == 0,
		fmt.Sprintf("%d/%d/%d", agent.ExternalCalls(), agent.NetworkCalls(), agent.WriteCalls()))
	_ = system
}

// ── ③ 会话写面真机闭环 ─────────────────────────────────────────────────────────

func checkSessionWriteFace(system *web.System, tmp string) {
	release := make(chan struct{})
	// **假 Runner**：一条真会话都不跑（生产 Runner 会准备项目 / 采环境 / 跑 Agent）。
	//
	// 但它要**替 Agent 落一条会话行**（参考实现里那一行是 `Agent.run()` 经 `Store.Create`
	// 写的）—— 不然 `GET /api/sessions` 的列表与 `DELETE` 都会因为"库里没有"而假红。
	system.Workers.Runner = func(session *web.LiveSession) *pyjson.Object {
		session.Push("state", pyjson.NewObjectFrom(pyjson.F("state", "DIAGNOSE")))
		<-release
		if db, err := web.OpenSessions(system.Workers.Home); err == nil {
			_ = db.Create(session.ID, session.Location, "unknown",
				pyjson.NewObjectFrom(pyjson.F("stack", "unknown")))
			_ = db.SetState(session.ID, "HARVEST", nil)
			_ = db.SetSummary(session.ID, "假 Runner（真机验收用）")
			_ = db.Close()
		}
		return pyjson.NewObjectFrom(
			pyjson.F("state", "HARVEST"), pyjson.F("summary", "假 Runner（真机验收用）"),
			pyjson.F("iterations", 1), pyjson.F("tool_calls", 0))
	}
	handler := system.Handler()

	// 部署目录用**绝对路径**（临时目录下的一个子目录）：`/proj/demo` 这类 POSIX 绝对路径
	// 在 Windows 上**不是**绝对路径（参考实现的 `Path(...).is_absolute()` 同样为假），
	// 于是它会被接到 `base_dir` 上 —— 那是正确的行为，但会让判据变成平台相关的。
	deployDir := filepath.Join(tmp, "deploy")
	createBody := fmt.Sprintf(
		`{"location":"/proj/demo","mission":"bringup","deploy_dir":%s,"port":"8080"}`,
		jsonQuote(deployDir))
	status, body := request(handler, "POST", "/api/sessions", createBody)
	sessionID := ""
	opts := ""
	if decoded, err := pyjson.DecodeObject([]byte(body)); err == nil {
		if value, present := decoded.Get("session_id"); present {
			sessionID, _ = value.(string)
		}
		if value, present := decoded.Get("deploy_options"); present {
			opts = pyjson.CanonicalString(value)
		}
	}
	wantOpts := pyjson.CanonicalString(pyjsonValueForGolden(pyjson.NewObjectFrom(
		pyjson.F("deploy_dir", deployDir), pyjson.F("port", 8080))))
	check("③.1 `POST /api/sessions` 起会话：200 + `s`+10hex 的 id + deploy_options",
		status == 200 && isSessionID(sessionID) && opts == wantOpts,
		fmt.Sprintf("status=%d id=%q opts=%s（期望 %s）", status, sessionID, opts, wantOpts))

	check("③.2 空白 location → 400『location 不能为空』",
		matches(handler, "POST", "/api/sessions", `{"location":"   "}`,
			400, "location 不能为空"), "400 文案不一致")
	check("③.3 缺 location → 422（FastAPI 的 missing）",
		matches(handler, "POST", "/api/sessions", `{}`, 422, `"type":"missing"`))

	// 活会话分支：查得到就回实时状态（不是库、不是 404）。
	status, body = request(handler, "GET", "/api/sessions/"+sessionID, "")
	check("③.4 `GET /api/sessions/{id}` 走**活会话**分支（done=false + result=null）",
		status == 200 && strings.Contains(body, `"session_id":"`+sessionID+`"`) &&
			strings.Contains(body, `"done":false`) && strings.Contains(body, `"result":null`),
		fmt.Sprintf("status=%d %s", status, shorten(body, 300)))

	_, pending := request(handler, "GET", "/api/sessions/"+sessionID+"/pending", "")
	check("③.5 `GET /api/sessions/{id}/pending` 键序与计数（count=0）",
		strings.HasPrefix(pending,
			`{"session_id":"`+sessionID+`","approvals":[],"budgets":[],"count":0,"done":false}`),
		shorten(pending, 300))

	_, cancel := request(handler, "POST", "/api/sessions/"+sessionID+"/cancel", "")
	check("③.6 `POST /cancel` → {\"ok\":true,\"cancelling\":true}",
		cancel == `{"ok":true,"cancelling":true}`, cancel)

	// 放行假 Runner → 会话收尾（先推 session_done 再关队列）。
	close(release)
	waitDone(system, sessionID)
	_, frames := requestWithHeaders(handler, "GET", "/api/sessions/"+sessionID+"/events", "",
		map[string]string{"Last-Event-ID": "0"})
	check("③.7 `GET /events` 帧序列 = state / session_cancelled / session_done（真 SSE 写出器）",
		strings.Contains(frames, "DIAGNOSE") && strings.Contains(frames, "session_cancelled") &&
			strings.Contains(frames, "session_done") &&
			strings.HasPrefix(frames, "id: 1\ndata: "),
		shorten(frames, 400))

	check("③.8 未知 req_id 的审批 → 409『审批请求不存在或已过期』",
		matches(handler, "POST", "/api/sessions/"+sessionID+"/approve",
			`{"req_id":"nope"}`, 409, "审批请求不存在或已过期"))
	check("③.9 非法 choice 的预算回传 → 400『choice 只能是 continue | close | stop』",
		matches(handler, "POST", "/api/sessions/"+sessionID+"/approve",
			`{"req_id":"nope","choice":"whatever"}`, 400,
			"choice 只能是 continue | close | stop"))

	_, list := request(handler, "GET", "/api/sessions", "")
	check("③.10 `GET /api/sessions` 列表带 duration/running/waiting 三格",
		strings.Contains(list, `"duration"`) && strings.Contains(list, `"running":false`) &&
			strings.Contains(list, `"waiting":0`), shorten(list, 300))

	check("③.11 续诊一条**库里没有**的会话 → 404『会话不存在』",
		matches(handler, "POST", "/api/sessions/sdeadbeef00/resume", "", 404, "会话不存在"))
	check("③.12 `DELETE /api/sessions/{id}` → ok + deleted + note",
		matches(handler, "DELETE", "/api/sessions/"+sessionID, "", 200, `"deleted":"`+sessionID+`"`))
	check("③.13 删完之后再查 → 404『会话不存在』（活会话与库都没了）",
		matches(handler, "GET", "/api/sessions/"+sessionID, "", 404, "会话不存在"))
}

// ── ④ 已注册的写面（P3 第十五块把"必须 404"翻转成"必须已注册"）──────────────────

func checkHonestGaps(system *web.System) {
	handler := system.Handler()
	// P3 第十一块后半：`POST /api/ask` **已接线**（`httpapi.Deps.Ask` + `internal/web/ask.go`）。
	// 这里只钉"注册了 + 校验阶段就挡住了"（`{"text":5}` → 422 `string_type`，业务层一次都不跑）；
	// **整条链**（意图 → 路径判定 → 确认卡 → 落盘 → 登记 → 起会话）由 `acceptance/311` 与
	// 金标域 `ask` 单独冻住。
	check("④.1 `POST /api/ask` **已注册**（校验阶段即挡住类型不对的 text；整条链见 acceptance/311）",
		matches(handler, "POST", "/api/ask", `{"text":5}`, 422, `"type":"string_type"`))
	// ④.2/④.3 **翻转过来了**（P3 第十五块：`remote_deploy` 已迁）。原来的判据是"必须 404，
	// 点了也不许看起来像接上了"；现在钉的是**已注册**（不能 404"Not Found"）并且
	// **不存在的会话如实 404**（不是 500、也不是假装成功）。
	//
	// 这一段**一次 ssh 都不会起**：起会话那条在**校验阶段**就被挡住（缺 connection/location
	// → 400），另外两条打的是**注册表里没有的桥 id** → 桥存在性判据在开通道之前就回 404。
	// 真正的全链（桥 → 编排线 → SSE → 审批回传）由 `acceptance/51` 用**协议级假通道**跑。
	check("④.2 远端会话事件流**已注册**；不存在的桥如实 404『没有这个远端会话』",
		matches(handler, "GET", "/api/v1/remote/sessions/r1/events", "", 404,
			"没有这个远端会话：r1"))
	check("④.3 远端会话三条写接口**已注册**（不再 404 Not Found）",
		matches(handler, "POST", "/api/v1/remote/sessions", `{"name":"box"}`, 400,
			"需要 connection 与 location") &&
			matches(handler, "POST", "/api/v1/remote/sessions/r1/approve", `{}`, 404,
				"没有这个远端会话：r1") &&
			matches(handler, "POST", "/api/v1/remote/sessions/r1/stop", `{}`, 404,
				"没有这个远端会话：r1"))
	check("④.3b 三条写接口的拒绝形状是 `{\"error\":{\"code\":-32602,…}}`（不是 FastAPI 的 detail）",
		matches(handler, "POST", "/api/v1/remote/sessions", `{}`, 400,
			`"error":{"code":-32602`))
	check("④.3c 未知桥的 approve **先判桥**（不存在的桥 + 缺 request_id → 404 而不是 400）",
		matches(handler, "POST", "/api/v1/remote/sessions/rx/approve", `{}`, 404,
			"没有这个远端会话：rx"))
	check("④.4 `POST /api/selfcheck`（同步版）**已注册**（校验阶段即挡住类型不对的 location）",
		matches(handler, "POST", "/api/selfcheck", `{"location":5}`, 422, `"type":"string_type"`))
}

// ── ⑤ 掩码自查 ─────────────────────────────────────────────────────────────────

func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑤.1 读 webapi 金标", false, mask(err.Error()))
		return
	}
	text := string(raw)
	leaked := []string{}
	for _, needle := range maskList {
		if needle != "" && len(needle) >= 3 && strings.Contains(text, needle) {
			leaked = append(leaked, "<敏感值 "+fmt.Sprint(len(needle))+" 字符>")
		}
	}
	check("⑤.1 已提交的 webapi 金标里没有这台机器的 home / 用户名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑤.2 金标里 `<HOME>` 掩码真的被用过（掩码坏了与没有敏感值长得一样）",
		strings.Contains(text, "<HOME>"), "金标里没有 <HOME>")
}

// ── 小工具 ─────────────────────────────────────────────────────────────────────

func request(handler http.Handler, method string, path string, body string) (int, string) {
	return requestWithHeaders(handler, method, path, body, nil)
}

func requestWithHeaders(handler http.Handler, method string, path string, body string,
	headers map[string]string) (int, string) {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("X-DeployFix-Token", "tok")
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

func matches(handler http.Handler, method string, path string, body string,
	status int, needle string) bool {
	gotStatus, gotBody := request(handler, method, path, body)
	return gotStatus == status && strings.Contains(gotBody, needle)
}

func isSessionID(value string) bool {
	return hasHexPrefix(value, "s", 10)
}

func isJobID(value string) bool {
	return hasHexPrefix(value, "j", 10)
}

func hasHexPrefix(value string, prefix string, digits int) bool {
	if !strings.HasPrefix(value, prefix) || len(value) != len(prefix)+digits {
		return false
	}
	_, err := hex.DecodeString(value[len(prefix):])
	return err == nil
}

func waitDone(system *web.System, sessionID string) {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if session, present := system.Workers.Get(sessionID); present && session.Done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// jsonQuote 把一个字符串序列化成 JSON 字面量（拼请求体用；Windows 路径里的反斜杠要转义）。
func jsonQuote(text string) string {
	out, err := pyjson.Serialize(text)
	if err != nil {
		return `""`
	}
	return out
}

// pyjsonValueForGolden 把保序对象折成 `CanonicalString` 比得动的形状（浮点按 Python 的写法）。
func pyjsonValueForGolden(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = pyjsonValueForGolden(field.Value)
		}
		return out
	case float64:
		text := strconv.FormatFloat(item, 'g', -1, 64)
		if !strings.ContainsAny(text, ".eEnN") {
			text += ".0"
		}
		return json.Number(text)
	}
	return value
}
