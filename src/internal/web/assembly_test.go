package web_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/web"
)

// 装配守卫（P3 第六块）：这一层最危险的错误不是"某条判据算错"，而是**装配悄悄缺一块**——
// 缺了 `LiveSession` 就永远没有活会话（404 却看起来像"没有这个会话"）、
// 缺了 `SelfcheckWork` 自检端点就不注册、缺了 Runner 会话起了却什么都不跑。
//
// 判据分三类：
//  1. **钩子逐项非 nil**（本层刻意不接的那一条**点名**写清理由）；
//  2. **必填项缺席当场 panic 点名**（不静默兜底）；
//  3. **闸门关着时 Build 一个原语都不碰**（落痕哨兵恒 0）。

func buildTestSystem(t *testing.T, gateEnv func(string) string) *web.System {
	t.Helper()
	return buildTestSystemAt(t, t.TempDir(), gateEnv)
}

func TestBuildResolvesJiuwenFromTheConfiguredEnvironment(t *testing.T) {
	runtimeDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(runtimeDir, "ojw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(runtimeDir, "python"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		filepath.Join("python", "python.exe"),
		"deployfix-mcp.exe",
	} {
		if err := os.WriteFile(filepath.Join(runtimeDir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	store, err := web.OpenSessions(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	system := web.Build(web.SystemOptions{
		Version:    "0.0.0-test",
		Home:       home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Token:      func() string { return "tok" },
		GateEnv: func(key string) string {
			if key == "DEPLOYFIX_JIUWEN_RUNTIME" {
				return runtimeDir
			}
			return ""
		},
		Sessions: store,
	})
	status := system.Deps.Jiuwen.Probe()
	if !strings.Contains(status.Detail, filepath.Join(runtimeDir, "ojw", "runtime.py")) {
		t.Fatalf("configured runtime was not selected: %+v", status)
	}
}

// buildTestSystemAt 同上，但 home 由调用方给 —— 判据要在 home 里**预置文件**
// （例如登记表 `deployed.json`）时用这一条。
func buildTestSystemAt(t *testing.T, home string, gateEnv func(string) string) *web.System {
	t.Helper()
	if gateEnv == nil {
		gateEnv = func(string) string { return "" }
	}
	store, err := web.OpenSessions(home)
	if err != nil {
		t.Fatalf("开会话库失败：%v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return web.Build(web.SystemOptions{
		Version:    "0.0.0-test",
		Home:       home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Token:      func() string { return "tok" },
		GateEnv:    gateEnv,
		Sessions:   store,
	})
}

// TestEveryHookIsWiredOrNamed 逐项断言注入面：接上的必须有值，**没接的必须点名**。
func TestEveryHookIsWiredOrNamed(t *testing.T) {
	system := buildTestSystem(t, nil)
	deps := system.Deps

	// 钩子字段名 → "这一轮刻意不接"的理由（空串 = 必须接上）。
	//
	// **空表**：P3 第十五块把最后一条"刻意不接"（`RemoteEvents`，远端编排链）接上了 ——
	// 于是这一层 48 个钩子**逐项都有值**（由下面那条"逐项非 nil"判据钉住）。
	deliberate := map[string]string{}
	typ := reflect.TypeOf(deps)
	value := reflect.ValueOf(deps)
	missing := []string{}
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		switch field.Type.Kind() {
		case reflect.Func, reflect.Pointer, reflect.Interface, reflect.Map,
			reflect.Slice, reflect.Chan:
		default:
			continue // 纯值字段（Version / ProtocolVersion / IndexHTML / PID）
		}
		if value.Field(index).IsNil() {
			if reason := deliberate[field.Name]; reason != "" {
				continue
			}
			missing = append(missing, field.Name)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("生产装配漏了这些注入点：%s（漏一个就是一个静默的装配缺口）",
			strings.Join(missing, "、"))
	}
	if deps.RemoteEvents == nil || deps.RemoteSessionStart == nil ||
		deps.RemoteSessionApprove == nil || deps.RemoteSessionStop == nil {
		t.Errorf("P3 第十五块：远端编排链四条钩子必须一起接上" +
			"（三条写 + 一条事件流；桥在 → 有流，是同一个存在性判据）")
	}
	if system.RemoteBridges == nil {
		t.Errorf("RemoteBridges 桥表必须挂到 System 上（验收要拿它读帧 / 看回收）")
	}
	// 三处 P3 第一块留下的"没填 → 不注册"的钩子必须真的接上了（这是本轮的要点）。
	if deps.SelfcheckWork == nil || deps.LiveSession == nil || deps.SessionEvents == nil {
		t.Fatalf("SelfcheckWork / LiveSession / SessionEvents 必须接上（P3 第六块）")
	}
}

// TestBuiltWebSystemCarriesJiuwenAutostart catches initialization-order bugs:
// the source can call AutoStartJiuwen while the shipped Runner still receives
// nil because the bridge is constructed later.
func TestBuiltWebSystemCarriesJiuwenAutostart(t *testing.T) {
	system := buildTestSystem(t, nil)
	if system.RunnerOptions.AutoStartJiuwen == nil {
		t.Fatal("Web Runner was assembled without the Jiuwen autostart hook")
	}
	if system.RunnerOptions.JiuwenSession == nil {
		t.Fatal("Web Runner was assembled without the Jiuwen approval bridge")
	}
	if system.RunnerOptions.WaitJiuwen == nil ||
		system.RunnerOptions.CancelJiuwen == nil {
		t.Fatal("Web Runner was assembled without the Jiuwen ownership hooks")
	}
}

// TestMandatoryOptionsPanicByName：必填项缺席**当场点名**（不静默兜底）。
func TestMandatoryOptionsPanicByName(t *testing.T) {
	cases := []struct {
		name string
		opts web.SystemOptions
		want string
	}{
		{"缺 Version", web.SystemOptions{Home: "/x", ConfigFile: "/x/config.toml"}, "Version"},
		{"缺 Home", web.SystemOptions{Version: "1", ConfigFile: "/x/config.toml"}, "Home"},
		{"缺 ConfigFile", web.SystemOptions{Version: "1", Home: "/x"}, "ConfigFile"},
	}
	for _, row := range cases {
		t.Run(row.name, func(t *testing.T) {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("%s 应当 panic", row.name)
				}
				text, _ := recovered.(string)
				if !strings.Contains(text, row.want) {
					t.Errorf("panic 文案没有点名 %q：%v", row.want, recovered)
				}
			}()
			web.Build(row.opts)
		})
	}
}

// TestLiveSessionWithoutRunnerPanics：起了会话却没有 Runner = 会话什么都不跑 —— 必须响亮。
func TestLiveSessionWithoutRunnerPanics(t *testing.T) {
	session := web.NewLiveSession("s1", "/proj", "", pyjson.NewObject(), nil,
		map[string]any{})
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("没装 Runner 时 `Start` 应当 panic")
		}
		if text, _ := recovered.(string); !strings.Contains(text, "Runner") {
			t.Errorf("panic 文案没有点名 Runner：%v", recovered)
		}
	}()
	session.Start()
}

// TestBuildTouchesNoPrimitive：**Build 只组装** —— 闸门全关时一个原语都不许碰。
//
// 这是"装配本身有副作用"那一类事故的判据（§10.4 第 55 条）：真起子进程 / 真出网 /
// 真写盘都只该发生在**业务路径**上，而不是"起个引擎就先探一圈机器"。
func TestBuildTouchesNoPrimitive(t *testing.T) {
	selfcheck.ResetSentinels()
	envfingerprint.ResetExternalCalls()
	agent.ResetSentinels()

	system := buildTestSystem(t, func(string) string { return "" })
	if system.Server == nil || system.Workers == nil {
		t.Fatal("Build 没交出 Server / Workers")
	}
	external, network, writes := selfcheck.ExternalCalls(), selfcheck.NetworkCalls(),
		selfcheck.WriteCalls()
	if external != 0 || network != 0 || writes != 0 {
		t.Errorf("装配时自检原语被碰了：external=%d network=%d write=%d",
			external, network, writes)
	}
	if envfingerprint.ExternalCalls() != 0 {
		t.Errorf("装配时环境指纹原语被碰了：%d", envfingerprint.ExternalCalls())
	}
	if agent.ExternalCalls() != 0 || agent.NetworkCalls() != 0 || agent.WriteCalls() != 0 {
		t.Errorf("装配时 Agent 原语被碰了：%d/%d/%d", agent.ExternalCalls(),
			agent.NetworkCalls(), agent.WriteCalls())
	}
}

// TestPreviously404EndpointsAreRegistered：P3 第一块那三处"没填 → 不注册"的端点，
// 这一轮必须真的注册了（判据选的是**不需要机器访问**的那几条路径）。
func TestPreviously404EndpointsAreRegistered(t *testing.T) {
	system := buildTestSystem(t, nil)
	handler := system.Handler()

	post := func(path string, body string) (int, string) {
		request := httptest.NewRequest("POST", path, strings.NewReader(body))
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}

	// ① `POST /api/selfcheck`：`location` 类型不对 → FastAPI 的 422（**不是 404**）——
	//    说明端点注册了、而且**在校验阶段就挡住了**（引擎一次都没跑）。
	status, body := post("/api/selfcheck", `{"location": 5}`)
	if status != 422 || !strings.Contains(body, `"loc":["body","location"]`) {
		t.Errorf("POST /api/selfcheck 应当 422（注册 + 校验）: %d %s", status, body)
	}
	// ② `POST /api/sessions`：空 body → 422「location 必填」（不是 404）。
	status, body = post("/api/sessions", `{}`)
	if status != 422 || !strings.Contains(body, `"type":"missing"`) {
		t.Errorf("POST /api/sessions 应当 422: %d %s", status, body)
	}
	// ③ `POST /api/sessions/{id}/cancel`：未知会话 → 404 **`会话不存在`**（走的是钩子，
	//    不是 httpapi 的 `Not Found`）——这是"活会话表真的接上了"的判据。
	status, body = post("/api/sessions/nope0000/cancel", `{}`)
	if status != 404 || !strings.Contains(body, "会话不存在") {
		t.Errorf("未知会话的 cancel 应当 404「会话不存在」: %d %s", status, body)
	}
	// ④ `POST /api/sessions/{id}/approve`：未知会话 + 缺 req_id → 422（注册了）。
	status, body = post("/api/sessions/nope0000/approve", `{}`)
	if status != 422 {
		t.Errorf("approve 缺 req_id 应当 422: %d %s", status, body)
	}
}

// TestSessionWriteErrorsCarryStatus：业务层交回的 `*HTTPError` 必须**带着状态码**
// 走到 FastAPI 的 `{"detail": …}` 形状上（409 / 400 各有专属文案）。
func TestSessionWriteErrorsCarryStatus(t *testing.T) {
	system := buildTestSystem(t, nil)
	handler := system.Handler()
	post := func(path string, body string) (int, string) {
		request := httptest.NewRequest("POST", path, strings.NewReader(body))
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}
	status, body := post("/api/sessions", `{"location":"   "}`)
	if status != 400 || !strings.Contains(body, "location 不能为空") {
		t.Errorf("空白 location 应当 400「location 不能为空」: %d %s", status, body)
	}
}

// TestSelfcheckWorkNamesTheUnmigratedFailure：项目接入失败 → **400 + 原样前缀**
// （参考实现 `HTTPException(400, f"项目接入失败: {exc}")`），不是 500、不是静默降级。
func TestSelfcheckWorkNamesTheUnmigratedFailure(t *testing.T) {
	deps := intake.System(intake.SystemOptions{GateEnv: func(string) string { return "" }})
	_, err := web.SelfcheckWork(deps, selfcheck.Deps{},
		envfingerprint.System(envfingerprint.SystemOptions{GateEnv: func(string) string { return "" }}),
		map[string]any{}, "/definitely/not/here", true, nil)
	if err == nil {
		t.Fatal("不存在的目录应当报错")
	}
	if !strings.HasPrefix(err.Error(), "项目接入失败: ") {
		t.Errorf("文案前缀不对：%s", err.Error())
	}
	status := 0
	if typed, ok := err.(interface{ HTTPStatus() int }); ok {
		status = typed.HTTPStatus()
	}
	if status != 400 {
		t.Errorf("状态码应当是 400（路由据此回 400），实际 %d", status)
	}
}

// TestSelfcheckWorkReadsTheLiveConfig 钉住"自检读的是**当前**配置，不是空表"。
//
// 用户 2026-09-23 报的原话：「粘贴到客户端的设置页面的 api key 点击保存之后就算开启新会话
// 还是会显示 **LLM 就绪 — 没有可用的 LLM provider（api_key 是占位符且无本地兜底）**」。
// 根因：`SelfcheckWork` 把 `Config` 写死成 `map[string]any{}`（参考实现那两处都是
// `_selfcheck_payload(env, _load_cfg(), …)`）⇒ providers 为空 ⇒ `CheckLLM` 直接落最后那一档，
// 用户填的 api_key 一个字节都没读到。
//
// 判据两条（都在**闸门全关**下跑，零外部调用）：
//   - 配置里有 ≥20 位的密钥 ⇒ LLM 那一行是 `ok` + 「密钥可用」（这条**不发任何请求**）；
//   - 配置是空表 ⇒ 正好是用户看到的那一句（把缺陷的形状冻住，别让它再回来）。
func TestSelfcheckWorkReadsTheLiveConfig(t *testing.T) {
	closed := func(string) string { return "" }
	intakeDeps := intake.System(intake.SystemOptions{GateEnv: closed})
	selfcheckDeps := selfcheck.System(selfcheck.SystemOptions{GateEnv: closed})
	envDeps := envfingerprint.System(envfingerprint.SystemOptions{GateEnv: closed})

	config := map[string]any{"llm": map[string]any{"providers": []any{
		map[string]any{"name": "api", "base_url": "https://api.deepseek.com/v1",
			"model": "deepseek-chat", "api_key": strings.Repeat("k", 35), "priority": 1},
	}}}
	payload, err := web.SelfcheckWork(intakeDeps, selfcheckDeps, envDeps, config, "", true, nil)
	if err != nil {
		t.Fatalf("自检报错：%v", err)
	}
	row := selfcheckRow(t, payload, "llm")
	if row["status"] != "ok" {
		t.Errorf("配了密钥却不是 ok：%v（%v）", row["status"], row["detail"])
	}
	if detail, _ := row["detail"].(string); !strings.Contains(detail, "密钥可用") {
		t.Errorf("没读到配置里的密钥：%q", detail)
	}

	empty, err := web.SelfcheckWork(intakeDeps, selfcheckDeps, envDeps, map[string]any{}, "", true, nil)
	if err != nil {
		t.Fatalf("空配置自检报错：%v", err)
	}
	row = selfcheckRow(t, empty, "llm")
	if row["status"] != "block" {
		t.Errorf("空配置应当是 block：%v", row["status"])
	}
	if detail, _ := row["detail"].(string); detail != "没有可用的 LLM provider（api_key 是占位符且无本地兜底）" {
		t.Errorf("空配置那一档的文案变了（用户报的就是这一句）：%q", detail)
	}
}

// selfcheckRow 从自检载荷里取一条 `checks`（按 `key` 找）。
func selfcheckRow(t *testing.T, payload any, key string) map[string]any {
	t.Helper()
	object, ok := payload.(*pyjson.Object)
	if !ok {
		t.Fatalf("载荷不是保序对象：%T", payload)
	}
	value, _ := object.Get("checks")
	checks, ok := value.([]any)
	if !ok {
		t.Fatalf("checks 不是数组：%T", value)
	}
	for _, raw := range checks {
		row, ok := raw.(*pyjson.Object)
		if !ok {
			continue
		}
		if name, _ := row.Get("key"); name == key {
			out := map[string]any{}
			for _, field := range row.Fields() {
				out[field.Key] = field.Value
			}
			return out
		}
	}
	t.Fatalf("checks 里没有 %q 那一行", key)
	return nil
}

// TestSessionRunnerCurrentConfigIsReadPerSession 钉住「设置页里每一项的生效范围 = session」
// 这句话的落点：Runner 每条会话**现读**配置。
//
// 只钉 `CurrentConfig()`（判据只有一个）：`RunSession` 与 `SpawnLocalSession` 都用它取配置，
// 而"每条会话都现读"这件事就在这里 —— 装配期快照读一次就再也不看文件了，正是用户报的
// 「新会话还是显示没有可用的 LLM provider」。
func TestSessionRunnerCurrentConfigIsReadPerSession(t *testing.T) {
	current := map[string]any{"llm": "第一版"}
	opts := web.SessionRunnerOptions{
		Config:     map[string]any{"llm": "装配期快照"},
		LoadConfig: func() map[string]any { return current },
	}
	if got := opts.CurrentConfig()["llm"]; got != "第一版" {
		t.Errorf("现读钩子没被用上：%v", got)
	}
	current = map[string]any{"llm": "第二版"}
	if got := opts.CurrentConfig()["llm"]; got != "第二版" {
		t.Errorf("第二次取还是旧值（钩子被缓存了？）：%v", got)
	}
	// 钩子返回 nil（读坏了）⇒ 回装配期快照，不许把配置整个抹成空表。
	opts.LoadConfig = func() map[string]any { return nil }
	if got := opts.CurrentConfig()["llm"]; got != "装配期快照" {
		t.Errorf("现读失败时应当回落到装配期快照：%v", got)
	}
	// 没有钩子（单测/金标）⇒ 快照；快照都没有 ⇒ 空表（不是 nil）。
	plain := web.SessionRunnerOptions{Config: map[string]any{"a": 1}}
	if got := plain.CurrentConfig()["a"]; got != 1 {
		t.Errorf("没有钩子时应当用 Config：%v", got)
	}
	if got := (web.SessionRunnerOptions{}).CurrentConfig(); got == nil {
		t.Error("两者都空时应当回空表，而不是 nil（nil 会让下游 panic）")
	}
}

// TestSessionDeployModeRule：`SessionWorker.__init__` 那条"空 = 用配置"的规则单独钉一条
// （金标里也冻了，这里再钉一次是为了让**装配点**自己就有判据）。
func TestSessionDeployModeRule(t *testing.T) {
	config := map[string]any{"deploy": map[string]any{"mode": "native"}}
	mode, err := web.SessionDeployMode("", config)
	if err != nil || mode != "local" {
		t.Errorf("空 deploy_mode 应当取配置里的 native → local，得到 %q / %v", mode, err)
	}
	mode, err = web.SessionDeployMode("container", config)
	if err != nil || mode != "container" {
		t.Errorf("显式 deploy_mode 应当覆盖配置，得到 %q / %v", mode, err)
	}
	if _, err := web.SessionDeployMode("nope", config); err == nil {
		t.Error("非法 deploy_mode 应当报错（→ 400）")
	}
}

// TestHTTPErrorIsRecognisedByHTTPAPI：`internal/web` 的错误类型要被 httpapi 的
// "带状态码的业务错误"那条路认出来（两包之间**只有一个接口**，不许反向 import）。
func TestHTTPErrorIsRecognisedByHTTPAPI(t *testing.T) {
	var err error = &web.HTTPError{Status: 409, Message: "审批请求不存在或已过期"}
	if _, ok := err.(interface{ HTTPStatus() int }); !ok {
		t.Fatal("*web.HTTPError 必须实现 HTTPStatus() int（httpapi 靠它选状态码）")
	}
	// 哨兵错误也在（调用方 `errors.As` 之外的直接比较）。
	if web.ErrSessionNotFound.HTTPStatus() != 404 {
		t.Errorf("ErrSessionNotFound 应当是 404")
	}
}

// TestW4EndpointsAreRegisteredAndRefuseSafely：W4 六条写/动作端点在**生产装配**下真的注册了，
// 而且**零副作用**（不弹选择器、不开文件管理器、不起子进程、不删目录）。
//
// 为什么判据选这几条请求形状：它们走到"业务层真的接了"那一格（404 vs 200/400 的区别），
// 同时全部落在**只读/拒绝**的分支上 —— 真机验收不许做会打断宿主的动作（§10.4 第 55 条）。
func TestW4EndpointsAreRegisteredAndRefuseSafely(t *testing.T) {
	system := buildTestSystem(t, nil)
	handler := system.Handler()

	call := func(method, path, body string) (int, string) {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}

	// ① `POST /api/v1/pick-folder` 的**远程**分支：纯文案，一步都不碰选择器。
	status, body := call("POST", "/api/v1/pick-folder", `{"remote":true}`)
	if status != 200 || !strings.Contains(body, `"supported":false`) ||
		!strings.Contains(body, "本机弹不出目录选择器") {
		t.Errorf("pick-folder 远程分支应当 200 + 原样拒绝文案：%d %s", status, body)
	}
	// ② `POST /api/v1/storage/data-dir` 的空目标 → 400（**没有真改数据目录指针**）。
	status, body = call("POST", "/api/v1/storage/data-dir", `{}`)
	if status != 400 || !strings.Contains(body, "没给目标目录") {
		t.Errorf("data-dir 空目标应当 400：%d %s", status, body)
	}
	// ③ `DELETE /api/v1/deployed/nope`（非 purge）→ 200 `{"ok":false}`（真读登记表，空表）。
	status, body = call("DELETE", "/api/v1/deployed/nope", ``)
	if status != 200 || body != `{"ok":false}` {
		t.Errorf("delete 非 purge 找不到应当 200 {\"ok\":false}：%d %s", status, body)
	}
	// ④ `?purge=1` 找不到 → 404（**没删任何目录**）。
	status, body = call("DELETE", "/api/v1/deployed/nope?purge=1", ``)
	if status != 404 || !strings.Contains(body, "没有这个项目：nope") {
		t.Errorf("delete purge 找不到应当 404：%d %s", status, body)
	}
	// ⑤ 动作面：项目不存在 → 404（**先查项目**）。
	status, body = call("POST", "/api/v1/deployed/nope/definitely-not-an-action", ``)
	if status != 404 || !strings.Contains(body, "没有这个项目：nope") {
		t.Errorf("动作面项目不存在应当 404：%d %s", status, body)
	}
	// ⑥ stop-holders：项目不存在 → 404（**先查项目、再看 targets**）。
	status, body = call("POST", "/api/v1/deployed/nope/stop-holders",
		`{"targets":[{"pid":1,"cmdline":"x"}]}`)
	if status != 404 || !strings.Contains(body, "没有这个项目：nope") {
		t.Errorf("stop-holders 项目不存在应当 404：%d %s", status, body)
	}
	// ⑦ `POST /api/v1/open-folder`：目录不存在 → 200 `{"ok":false}`（**不开文件管理器**）。
	status, body = call("POST", "/api/v1/open-folder", `{"location":"/df-web-assembly-missing"}`)
	if status != 200 || !strings.Contains(body, "目录不存在") {
		t.Errorf("open-folder 目录不存在应当 200 + 原样文案：%d %s", status, body)
	}
	// ⑧ **判别性**：同一条请求打**空壳装配**（只接 Version/Token）→ 404。
	//    生产装配回 200/400 而空壳回 404 —— 这条差异就是"端点真的接上了"的判据本身
	//    （一个"看着能跑"的空壳在这里当场露馅）。
	shell := httpapi.New(httpapi.Deps{Version: "0.0.0-test",
		Token: func() string { return "tok" }}).Handler()
	for _, row := range []struct{ method, path, body string }{
		{"POST", "/api/v1/pick-folder", `{"remote":true}`},
		{"POST", "/api/v1/storage/data-dir", `{}`},
		{"DELETE", "/api/v1/deployed/nope", ``},
		{"POST", "/api/v1/deployed/nope/status", ``},
		{"POST", "/api/v1/deployed/nope/stop-holders", `{"targets":[1]}`},
		{"POST", "/api/v1/open-folder", `{"location":"/df-web-assembly-missing"}`},
	} {
		request := httptest.NewRequest(row.method, row.path, strings.NewReader(row.body))
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		shell.ServeHTTP(recorder, request)
		if recorder.Code != 404 {
			t.Errorf("空壳装配下 %s %s 应当 404（判别性），实际 %d：%s",
				row.method, row.path, recorder.Code, recorder.Body.String())
		}
	}
}

// TestServerIsAnHTTPHandler：`engine serve` 拿到的是一个真 `http.Handler`
// （`internal/engine.Serve` 的 `RunApp` 会 `app.(http.Handler)` 断言）。
func TestServerIsAnHTTPHandler(t *testing.T) {
	system := buildTestSystem(t, nil)
	handler := system.Handler()
	if handler == nil {
		t.Fatal("Handler() 不能是 nil")
	}
	var _ = httpapi.ProtocolVersion
	request := httptest.NewRequest("GET", "/api/v1/health", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "0.0.0-test") {
		t.Errorf("health 应当 200 且带版本：%d %s", recorder.Code, recorder.Body.String())
	}
}
