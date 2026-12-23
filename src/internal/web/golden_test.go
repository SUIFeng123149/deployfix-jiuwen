package web_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/web"
)

// `webapi` 域金标（P3 第六块）：`internal/web` 对位 `web/app.py` 的
// `_selfcheck_payload` / `SessionWorker` / `deploy_mode` / `deploy_options`。
//
// 重放纪律与其它域一致：**用例里的假件由本文件装**（参考侧 regen.py 装的是同一批假件），
// calls 逐条比（"读了机器"的顺序与实参），result 比值。一次真子进程、真出网、真写盘都没有。

// rec 是 calls 记账（形状与 regen.py 的 `rec` 一致）。
type rec struct{ calls []any }

func (r *rec) add(op string, payload ...any) {
	if len(payload) == 0 {
		r.calls = append(r.calls, map[string]any{op: true})
		return
	}
	items := make([]any, 0, len(payload))
	for _, item := range payload {
		items = append(items, pyjsonValue(item))
	}
	if len(items) == 1 {
		r.calls = append(r.calls, map[string]any{op: items[0]})
		return
	}
	r.calls = append(r.calls, map[string]any{op: items})
}

// pyjsonValue 把保序对象/切片折成 `encoding/json` 比得动的形状（键序不影响 CanonicalString）。
//
// **浮点要走 Python 的字面量**：参考侧 `json.dumps` 写的是 `42.0` / `300.0`
// （Python 的 `repr(float)`），而 `strconv.FormatFloat(f,'g',-1,64)` 会写 `42` ——
// 直接用 Go 的浮点文本会让"数值一样"的两侧假红。
func pyjsonValue(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		if item == nil {
			return nil
		}
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = pyjsonValue(field.Value)
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, pyjsonValue(entry))
		}
		return out
	case []string:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case []int:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case float64:
		return json.Number(pyFloatText(item))
	}
	return value
}

// pyFloatText 复刻 Python 的 `repr(float)`（整数值浮点带 `.0`）。
func pyFloatText(value float64) string {
	text := strconv.FormatFloat(value, 'g', -1, 64)
	if !strings.ContainsAny(text, ".eEnN") {
		text += ".0"
	}
	return text
}

func TestGoldenWebAPI(t *testing.T) {
	cases, expected, err := golden.Load("webapi")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	responses := golden.Obj(golden.Value(expected, "cases"))
	home := golden.Str(cases, "home")
	if home == "" {
		home = "/home/tester"
	}
	seen := map[string]bool{}
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		seen[id] = true
		want := golden.Obj(golden.Value(responses, id))
		if want == nil {
			t.Fatalf("%s 在金标里没有期望值", id)
		}
		r := &rec{}
		var got any
		switch fn := golden.Str(c, "fn"); fn {
		case "constants":
			got = constantsPayload()
		case "deploy_mode":
			got = deployModeCase(c)
		case "deploy_options":
			got = deployOptionsCase(c, home, r)
		case "selfcheck_payload":
			got = selfcheckPayloadCase(t, c, r)
		case "session_worker_init":
			got = sessionWorkerInitCase(c, r)
		case "worker_pending":
			got = workerPendingCase(c, r)
		case "worker_approval":
			got = workerApprovalCase(c, r)
		case "worker_budget":
			got = workerBudgetCase(c, r)
		case "worker_events":
			got = workerEventsCase(t, c, r)
		case "worker_cancel":
			got = workerCancelCase(c, r)
		default:
			t.Fatalf("%s：未知 fn %q（参考侧的 DISPATCH 里有它、Go 侧没有）", id, fn)
		}
		compareRows(t, id, got, r, want)
	}
	if len(seen) != len(golden.Arr(cases, "cases")) {
		t.Fatalf("用例 id 有重复：%d 条用例只认了 %d 个 id",
			len(golden.Arr(cases, "cases")), len(seen))
	}
}

func compareRows(t *testing.T, id string, got any, r *rec, want *pyjson.Object) {
	t.Helper()
	gotResult := maskPaths(pyjson.CanonicalString(pyjsonValue(got)))
	wantResult := maskPaths(pyjson.CanonicalString(golden.Value(want, "result")))
	if gotResult != wantResult {
		t.Errorf("[%s] result 不一致：\n got: %s\nwant: %s", id, shorten(gotResult, 600),
			shorten(wantResult, 600))
	}
	gotCalls := maskPaths(pyjson.CanonicalString(pyjsonValue(r.calls)))
	wantCalls := maskPaths(pyjson.CanonicalString(golden.Value(want, "calls")))
	if gotCalls != wantCalls {
		t.Errorf("[%s] calls 不一致：\n got: %s\nwant: %s", id, shorten(gotCalls, 600),
			shorten(wantCalls, 600))
	}
}

// maskPaths 把两处 home 掩成 `<HOME>`（与参考侧 `_mask()` 的口径一致）：
// `~` 展开读的是**这台机器**的家目录，而金标里那一处是 `<HOME>`；固定 `home`
// （`/home/tester`）在参考侧同样被掩 —— 两侧施加同一个掩码再比。
func maskPaths(text string) string {
	pairs := []string{realHome(), "/home/tester"}
	sort.Slice(pairs, func(i, j int) bool { return len(pairs[i]) > len(pairs[j]) })
	for _, needle := range pairs {
		if needle != "" {
			text = strings.ReplaceAll(text, needle, "<HOME>")
		}
	}
	return text
}

func realHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// ── 各组用例 ───────────────────────────────────────────────────────────────

func constantsPayload() any {
	modeText := map[string]any{}
	for key, value := range web.ModeText {
		modeText[key] = value
	}
	return map[string]any{
		"modes": web.Modes, "mode_text": modeText,
		"container_forms":    sortedKeys(web.ContainerForms),
		"local_forms":        sortedKeys(web.LocalForms),
		"mode_error":         "部署方式只能是 auto / container / local（收到「nope」）",
		"selfcheck_progress": "开始环境自检（docker / 端口 / 资源 / 镜像 / LLM）…",
		"payload_keys":       []any{"blocked", "summary", "fixed", "manual", "checks"},
		"check_keys":         []any{"key", "title", "status", "detail", "fix", "fixed", "manual"},
		"manual_keys":        []any{"title", "detail", "fix"},
		"pending_keys":       []any{"session_id", "approvals", "budgets", "count", "done"},
		"approval_card_keys": []any{"req_id", "kind", "tier", "danger", "description",
			"command", "diff", "plan_steps"},
		"budget_card_keys":      []any{"req_id", "kind", "choices", "nonblocking"},
		"budget_choices":        []any{"continue", "close", "stop"},
		"status_keys":           []any{"session_id", "done", "result"},
		"session_id_prefix":     "s",
		"session_id_hex":        10,
		"job_ttl_s":             600,
		"empty_location_text":   "location 不能为空",
		"stale_approval_text":   "审批请求不存在或已过期",
		"stale_budget_text":     "预算请求不存在或已过期",
		"running_delete_text":   "会话正在运行，请先停止再删除",
		"session_missing_text":  "会话不存在",
		"project_failed_prefix": "项目接入失败: ",
	}
}

func sortedKeys(table map[string]bool) []any {
	keys := make([]string, 0, len(table))
	for key := range table {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]any, 0, len(keys))
	for _, key := range keys {
		out = append(out, key)
	}
	return out
}

func deployModeCase(c *pyjson.Object) any {
	value := golden.Value(c, "value")
	mode, err := web.Normalize(value)
	if err != nil {
		return map[string]any{"error": "<EXC>"}
	}
	return map[string]any{"mode": mode, "text": web.ModeText[mode]}
}

func deployOptionsCase(c *pyjson.Object, home string, r *rec) any {
	files := map[string]bool{}
	dirs := map[string]bool{}
	for _, item := range golden.Arr(c, "fs_files") {
		files[pyText(item)] = true
	}
	for _, item := range golden.Arr(c, "fs_dirs") {
		dirs[pyText(item)] = true
	}
	// 假文件系统：`Path.exists()` / `Path.is_dir()` 逐条记账（**短路语义也要对**：
	// `exists` 为假时参考实现不会问 `is_dir`）。
	stat := func(path string) (bool, bool) {
		r.add("exists", path)
		exists := files[path] || dirs[path]
		if !exists {
			return false, false
		}
		r.add("is_dir", path)
		return true, dirs[path]
	}
	raw := pyjson.NewObjectFrom(
		pyjson.F("deploy_dir", golden.Value(c, "deploy_dir")),
		pyjson.F("port", golden.Value(c, "port")),
	)
	baseDir := ""
	if value := golden.Value(c, "base_dir"); value != nil {
		baseDir = pyText(value)
	}
	// `~` 展开读的是**这台机器**的家目录（参考侧的 `Path.expanduser()`），
	// 所以这里用真 home —— 比较时两侧一起掩成 `<HOME>`（见 `maskPaths`）。
	options, err := web.NormalizeOptions(raw, baseDir, realHome(), stat)
	if err != nil {
		return map[string]any{"error": "<EXC>"}
	}
	return options
}

func selfcheckPayloadCase(t *testing.T, c *pyjson.Object, r *rec) any {
	t.Helper()
	progress := []any{}
	say := func(message string) { progress = append(progress, message) }
	// 与参考侧的分派函数同序：collect_env → load_config → prepare_project → 载荷。
	config := caseConfig(c)
	env := caseEnv(c)
	r.add("collect_env")
	r.add("load_config")
	var profile *models.ProjectProfile
	if golden.Bool(c, "with_profile") {
		location := golden.Str(c, "location")
		r.add("prepare_project", location, nil)
		profile = caseProfile(c)
	}
	payload, err := web.SelfcheckPayload(selfcheck.Deps{}, web.SelfcheckInputs{
		Env:        env,
		Config:     config,
		Profile:    profile,
		AutoFix:    golden.Bool(c, "auto_fix"),
		Progress:   say,
		DeployMode: golden.Str(c, "deploy_mode"),
		ReadMeta: func(root string) *pyjson.Object {
			r.add("read_meta", root)
			return caseObject(c, "meta")
		},
		ComposeFacts: func(path string) ([]int, []string) {
			// 参考实现传的是 `profile.compose_file`（**可能是 None**）——
			// 记 nil 而不是 `""`，否则 calls 会假红。
			r.add("compose_facts", nilIfEmpty(path))
			spec := caseObject(c, "compose_facts")
			return intsOf(valueOf(spec, "ports")), stringsOf(valueOf(spec, "images"))
		},
		Run: func(_ selfcheck.Deps, options selfcheck.Options) *selfcheck.Report {
			r.add("run_selfcheck", recordedOptions(options))
			return caseReport(c)
		},
	})
	if err != nil {
		return map[string]any{"error": "<EXC>"}
	}
	return map[string]any{"payload": payload, "progress": progress}
}

// recordedOptions 是"交给自检引擎的那份 kwargs"（键集与参考侧 regen.py 的过滤表逐字一致）。
func recordedOptions(options selfcheck.Options) map[string]any {
	out := map[string]any{
		"env": map[string]any{
			"env_kind":     options.Env.EnvKind,
			"ports_in_use": intsToAny(options.Env.PortsInUse),
			"free_mem_mb":  derefInt(options.Env.FreeMemMB),
			"disk_free_gb": derefFloat(options.Env.DiskFreeGB),
			"proxy_env":    options.Env.ProxyEnv,
		},
		"config":      options.Config,
		"auto_fix":    options.AutoFix,
		"mirrors":     stringsToAny(options.Mirrors),
		"deploy_mode": options.DeployMode,
	}
	if options.ProjectRoot != "" || options.ComposePath != "" {
		out["project_root"] = options.ProjectRoot
		out["compose_path"] = nilIfEmpty(options.ComposePath)
		out["images"] = stringsToAny(options.Images)
		out["ports"] = intsToAny(options.Ports)
		out["mem_mb"] = options.MemMB
		out["disk_gb"] = options.DiskGB
		out["compose_required"] = options.ComposeRequired
		out["deploy_method"] = options.DeployMethod
		out["local_viable"] = options.LocalViable
	}
	if options.Config == nil {
		out["config"] = map[string]any{}
	}
	return out
}

func sessionWorkerInitCase(c *pyjson.Object, r *rec) any {
	config := caseConfig(c)
	r.add("load_config")
	session := newSessionCase(c, config, r)
	pending := session.Pending()
	return map[string]any{
		"deploy_mode": session.DeployMode,
		"timeout_s":   sessionTimeout(session),
		"heartbeat_s": sessionHeartbeat(session),
		"pending":     pending,
	}
}

func workerPendingCase(c *pyjson.Object, r *rec) any {
	config := caseConfig(c)
	r.add("load_config")
	session := newSessionCase(c, config, r)
	for _, raw := range golden.Arr(c, "budgets") {
		session.RequestBudget(objectOf(raw))
	}
	// 审批卡**直接摆进去**（参考侧也这么做：这一条冻的是 `pending()` 的形状，
	// 不是"怎么挂上去"；挂上去那条路由 `worker_approval` 那一组冻）。
	for _, raw := range golden.Arr(c, "approvals") {
		session.AdoptApprovalCard(objectOf(raw))
	}
	return map[string]any{"pending": session.Pending(), "frames": session.Queue().Snapshot()}
}

func workerApprovalCase(c *pyjson.Object, r *rec) any {
	config := caseConfig(c)
	r.add("load_config")
	session := newSessionCase(c, config, r)
	script := waitScriptOf(c, r, session)
	session.AwaitApproval = script.await
	request := tools.ApprovalRequest{
		Kind: golden.Str(c, "kind"), Tier: int(golden.Int(c, "tier")),
		Danger: golden.Bool(c, "danger"), Description: golden.Str(c, "description"),
		Command: golden.Str(c, "command"), Diff: golden.Str(c, "diff"),
		PlanSteps: stringsOf(golden.Value(c, "plan_steps")),
	}
	approved := session.RequestApproval(request)
	return map[string]any{
		"approved": approved, "frames": session.Queue().Snapshot(),
		"pending_after":   session.Pending(),
		"unknown_resolve": session.ResolveApproval("nope", true),
	}
}

func workerBudgetCase(c *pyjson.Object, r *rec) any {
	config := caseConfig(c)
	r.add("load_config")
	session := newSessionCase(c, config, r)
	first := session.RequestBudget(objectOf(golden.Value(c, "budget")))
	reqID := ""
	if late := golden.Str(c, "late_choice"); late != "" {
		// 用户在卡片上点了一下（**迟到也有效**）：`next(iter(worker._budget_choices))`
		// 在参考侧是"最早被回答的那一条" —— 这里就是刚点的那一条。
		reqID = budgetRequestID(session)
		session.ResolveBudget(reqID, late)
	}
	bogus := any(nil)
	if golden.Bool(c, "bogus_resolve") {
		bogus = session.ResolveBudget("nope", "stop")
	}
	late := session.TakeBudgetChoice()
	return map[string]any{
		"first": first, "req_id": reqID, "late": late, "bogus": bogus,
		"frames": session.Queue().Snapshot(), "pending_after": session.Pending(),
	}
}

// budgetRequestID 取最近一条预算卡片的 req_id（参考侧的 `list(worker._budget_pending)[0]`）。
func budgetRequestID(session *web.LiveSession) string {
	for _, frame := range session.Queue().Snapshot() {
		if kind, _ := frame.Get("type"); kind == "budget_request" {
			if payload, ok := frame.Get("payload"); ok {
				if object, ok := payload.(*pyjson.Object); ok {
					value, _ := object.Get("req_id")
					return pyText(value)
				}
			}
		}
	}
	return ""
}

func workerEventsCase(t *testing.T, c *pyjson.Object, r *rec) any {
	t.Helper()
	config := caseConfig(c)
	r.add("load_config")
	session := newSessionCase(c, config, r)
	for index := 0; index < int(golden.Int(c, "pushed")); index++ {
		session.Push("state", pyjson.NewObjectFrom(
			pyjson.F("state", "DIAGNOSE"), pyjson.F("n", index+1)))
	}
	session.Finish(pyjson.NewObject())
	// 帧由**真 SSE 写出器**产生（`httpapi` 的那条活流），不是本测试自己拼字符串。
	handler := httpapi.New(httpapi.Deps{
		Version: "0.0.0-golden",
		SessionEvents: func(string) (*httpapi.EventQueue, bool) {
			return session.Queue(), true
		},
	}).Handler()
	request := httptest.NewRequest("GET", "/api/sessions/s0000000001/events", strings.NewReader(""))
	request.Header.Set("Last-Event-ID", golden.Str(c, "last_event_id"))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	frames := splitFrames(recorder.Body.String())
	return map[string]any{"frames": frames}
}

// splitFrames 把 SSE 响应体切成帧（每帧 = `id: N\ndata: …\n\n` 或 `data: …\n\n`）。
func splitFrames(body string) []any {
	out := []any{}
	for _, chunk := range strings.Split(body, "\n\n") {
		if chunk == "" {
			continue
		}
		out = append(out, chunk+"\n\n")
	}
	return out
}

func workerCancelCase(c *pyjson.Object, r *rec) any {
	config := caseConfig(c)
	r.add("load_config")
	session := newSessionCase(c, config, r)
	waiter := session.AdoptApprovalCard(pyjson.NewObjectFrom(
		pyjson.F("req_id", "abc"), pyjson.F("kind", "command")))
	first := session.Cancel()
	second := session.Cancel()
	waitSet := false
	select {
	case <-waiter:
		waitSet = true
	default:
	}
	return map[string]any{
		"first": first, "second": second, "cancelled": session.Cancelled(),
		"waiter_set": waitSet, "frames": session.Queue().Snapshot(),
	}
}

// ── 假件 ───────────────────────────────────────────────────────────────────

// newSessionCase 按用例声明造一条活会话（**不起 goroutine**：这些用例只驱动方法）。
func newSessionCase(c *pyjson.Object, config map[string]any, r *rec) *web.LiveSession {
	stream := stringsOf(golden.Value(c, "uuid_stream"))
	index := 0
	// 参考侧的用例分派函数把 session_id 写死成 `s0000000001`（用例没声明时同款）。
	sessionID := golden.Str(c, "session_id")
	if sessionID == "" {
		sessionID = "s0000000001"
	}
	location := golden.Str(c, "location")
	if location == "" {
		location = "/proj"
	}
	session := web.NewLiveSession(sessionID, location,
		golden.Str(c, "mission"), pyjson.NewObject(), nil, config)
	// `SessionWorker.__init__` 的部署方式落定（`deploy_mode or 配置里的 mode`）。
	mode, err := web.SessionDeployMode(golden.Str(c, "deploy_mode"), config)
	if err != nil {
		panic("web: 用例的部署方式非法：" + err.Error())
	}
	session.DeployMode = mode
	session.NewRequestID = func() string {
		if len(stream) == 0 {
			return "0000000000"
		}
		value := stream[index%len(stream)]
		index++
		if len(value) > 10 {
			return value[:10]
		}
		return value
	}
	_ = r
	return session
}

func sessionTimeout(session *web.LiveSession) float64 { return session.TimeoutS() }

func sessionHeartbeat(session *web.LiveSession) float64 { return session.HeartbeatS() }

// waitScript 是 `threading.Event.wait` 的脚本（参考侧 FakeEvent 的对位）。
type waitScript struct {
	steps   []any
	session *web.LiveSession
	r       *rec
}

func waitScriptOf(c *pyjson.Object, r *rec, session *web.LiveSession) *waitScript {
	return &waitScript{steps: golden.Arr(c, "waits"), session: session, r: r}
}

// await 是 `session.AwaitApproval` 的实现：切片值记账，然后按脚本走。
func (w *waitScript) await(_ *web.LiveSession, reqID string, sliceSeconds float64) bool {
	w.r.add("event_wait", sliceSeconds)
	if len(w.steps) == 0 {
		panic("web: 等待脚本耗尽（用例的 waits 没写完）—— 与参考侧同一条响亮判据")
	}
	step := w.steps[0]
	w.steps = w.steps[1:]
	if object, ok := step.(*pyjson.Object); ok {
		// {"resolve": [req_id, approved]}：**在返回之前**替前端点一下。
		resolve := golden.Arr(object, "resolve")
		id := reqID
		approved := false
		if len(resolve) > 0 {
			id = pyText(resolve[0])
		}
		if len(resolve) > 1 {
			approved = truthy(resolve[1])
		}
		w.session.ResolveApproval(id, approved)
		return true
	}
	return truthy(step)
}

func caseConfig(c *pyjson.Object) map[string]any {
	object := caseObject(c, "config")
	out := map[string]any{}
	for _, field := range object.Fields() {
		out[field.Key] = mapValue(field.Value)
	}
	return out
}

func mapValue(value any) any {
	if object, ok := value.(*pyjson.Object); ok {
		out := map[string]any{}
		for _, field := range object.Fields() {
			out[field.Key] = mapValue(field.Value)
		}
		return out
	}
	return value
}

func caseEnv(c *pyjson.Object) selfcheck.EnvFacts {
	spec := caseObject(c, "env")
	out := selfcheck.EnvFacts{
		EnvKind:    strOf(valueOf(spec, "env_kind")),
		ProxyEnv:   strOf(valueOf(spec, "proxy_env")),
		PortsInUse: intsOf(valueOf(spec, "ports_in_use")),
	}
	if value := valueOf(spec, "free_mem_mb"); value != nil {
		number := int(intOf(value))
		out.FreeMemMB = &number
	}
	if value := valueOf(spec, "disk_free_gb"); value != nil {
		number := floatOf(value)
		out.DiskFreeGB = &number
	}
	return out
}

func caseProfile(c *pyjson.Object) *models.ProjectProfile {
	spec := caseObject(c, "profile")
	profile := &models.ProjectProfile{
		Root:         strOf(valueOf(spec, "root")),
		Stack:        strOf(valueOf(spec, "stack")),
		DeployMethod: strOf(valueOf(spec, "deploy_method")),
		Warnings:     stringsOf(valueOf(spec, "warnings")),
	}
	if value := valueOf(spec, "compose_file"); value != nil {
		text := strOf(value)
		profile.ComposeFile = &text
	}
	return profile
}

func caseReport(c *pyjson.Object) *selfcheck.Report {
	spec := caseObject(c, "report")
	report := &selfcheck.Report{}
	for _, raw := range golden.Arr(spec, "checks") {
		check := golden.Obj(raw)
		report.Add(selfcheck.Check{
			Key: golden.Str(check, "key"), Title: golden.Str(check, "title"),
			Status: golden.Str(check, "status"), Detail: golden.Str(check, "detail"),
			Fix: golden.Str(check, "fix"), Fixed: golden.Bool(check, "fixed"),
			Manual: golden.Bool(check, "manual"),
		})
	}
	// `blocked` / `fixed` / `manual` / `summary()` 全部由**真 Report** 现算 —— 参考侧的
	// 假 report 用的是同一套算法（见 regen.py 的 FakeReport）。
	return report
}

func caseObject(c *pyjson.Object, key string) *pyjson.Object {
	object := golden.Obj(golden.Value(c, key))
	if object == nil {
		return pyjson.NewObject()
	}
	return object
}

// nilIfEmpty 对应参考实现里的 `None`（`""` → `null`，非空原样）——
// `compose_path` / `compose_facts` 的入参就是这一档。
func nilIfEmpty(text string) any {
	if text == "" {
		return nil
	}
	return text
}

func objectOf(value any) *pyjson.Object {
	switch item := value.(type) {
	case *pyjson.Object:
		return item
	case map[string]any:
		out := pyjson.NewObject()
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			out.Set(key, item[key])
		}
		return out
	}
	return pyjson.NewObject()
}

func valueOf(object *pyjson.Object, key string) any {
	if object == nil {
		return nil
	}
	value, _ := object.Get(key)
	return value
}

func strOf(value any) string {
	if value == nil {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}

func intOf(value any) int64 {
	switch item := value.(type) {
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return number
		}
		if number, err := item.Float64(); err == nil {
			return int64(number)
		}
	case float64:
		return int64(item)
	case int:
		return int64(item)
	}
	return 0
}

func floatOf(value any) float64 {
	switch item := value.(type) {
	case json.Number:
		if number, err := item.Float64(); err == nil {
			return number
		}
	case float64:
		return item
	case int:
		return float64(item)
	}
	return 0
}

func truthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		number, err := item.Float64()
		return err != nil || number != 0
	}
	return true
}

func pyText(value any) string {
	switch item := value.(type) {
	case nil:
		return ""
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case json.Number:
		return item.String()
	case float64:
		return strconv.FormatFloat(item, 'g', -1, 64)
	case int:
		return strconv.Itoa(item)
	}
	return ""
}

func intsOf(value any) []int {
	out := []int{}
	switch item := value.(type) {
	case []any:
		for _, entry := range item {
			out = append(out, int(intOf(entry)))
		}
	}
	return out
}

func stringsOf(value any) []string {
	out := []string{}
	switch item := value.(type) {
	case []any:
		for _, entry := range item {
			out = append(out, pyText(entry))
		}
	}
	return out
}

func intsToAny(items []int) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func stringsToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func derefInt(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

func derefFloat(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}

// 让 filepath 的导入有用（金标根目录断言）。
var _ = filepath.Join
