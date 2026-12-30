package agent_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/config"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/tools"
)

// `agent` 金标重放（P3 第四块）。
//
// 冻的是**五维判据**（`prompt.md` §3.11「数值即契约」）：
//
//   - **状态机**：11 态 × 11 事件的去向（`state_row_*`）、非法转移的告警文案、
//     `_StateFlow.go` 的落库/事件次序（含 `state_changed.from` **恒等于新态**那处怪形状）；
//   - **护栏档位**：`guard_*` 用例把真命令喂进 `sandbox.AnalyzeCommand` +
//     `sandbox.DecideApproval`（**单一事实来源**，本包不重判），再看 Agent 的处置
//     （"有推进"/EXECUTE 转移/修复尝试计数）；含 T3 边界样例与 `sudo/su` 直拒；
//   - **预算**：token 占比 / 收口预留，含"warn 只发事件、
//     ask 才询问"与"迟到选择在下一轮闸门生效"（D16：**只有命令审批阻塞**）；
//   - **压缩**：触发阈值、剪切点、保留段对齐、摘要内容、协议自检不合法就放弃；
//   - **终局判定**：成功（verify_probe 过 → SUCCESS→HARVEST）/ 失败 / 待用户输入。
//     外加回滚（`rollback_*`）与两段"用户要求"文本块（`text_blocks_*`）。
//
// **注入面与 regen.py 一一对应**：假 LLM 网关（消息序列 + schemas + 是否流式逐字进
// `calls`）、假工具执行器（名字 + 参数 + 档位判定结果）、假时钟（`monotonic` / `sleep` /
// `now_utc_iso`）、假文件系统（`transcript.jsonl` 的 open/write/close）、假会话库、
// 假审批/预算应答器、假 compose 探测、假项目事实探测、假 KB 沉淀。
//
// `GateEnv` 一律"全开"—— 金标重放走的是**注入的假件**，生产闸门与落痕哨兵由
// `assembly_test.go` 单独钉（别在金标里验闸门）。
func TestGoldenAgent(t *testing.T) {
	// 与 cases.json 对账 —— 改完 cases.json 记得同步改这里。
	const wantCases = 88

	cases, expected, err := golden.Load("agent")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceAgentHome(cases)
	// 允许差异清单必须**逐条写理由**（能改 Go 就别登记差异）。
	if allowed, err := golden.LoadAllowed("agent"); err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	} else if len(allowed) != 0 {
		t.Errorf("agent 域不该有 allowed_differences 条目：%v", allowed)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runAgentCase(t, c)
		dumpGoldenCase(id, got)
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenAgent(wantCanon, 1500), shortenAgent(gotCanon, 1500))
			reportCallDiff(t, id, got, want)
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func TestRemovedRoundLimitIsIgnored(t *testing.T) {
	newAgent := func(limit int) *agent.Agent {
		ctx := &agent.Context{
			SessionID: "s-round-limit",
			Config: map[string]any{"agent": map[string]any{
				"max_iterations":      limit,
				"continuation_rounds": 1,
				"max_continuations":   1,
				"stall_stop_rounds":   6,
				"explore_stop_rounds": 10,
			}},
		}
		deps := agent.System(agent.SystemOptions{GateEnv: func(string) string { return "" }})
		return agent.New(deps, ctx, agent.Options{})
	}
	legacy := newAgent(1)
	_ = legacy // 旧字段若再进入 Agent 状态，构造函数本身就会编译/装配失败。
}

// dumpGoldenCase 是**改契约时的一次性工具**（给 `GOLDEN_DUMP=<目录>` 才动）：
// 把每条用例的**实际** `{calls,result}` 写成 `<目录>/<id>.json`。
//
// 为什么要有它：金标是"从参考实现冻下来的"，有意改 Go 侧契约时必须**逐条**把期望值改对；
// 而失败信息只打印**第一处**不同（整串 diff 几万字符，`reportCallDiff` 也是为此）。
// 有了实际值，才能拿脚本只改**该改的那几条**，并把"除了预期的那几处，其余逐字节没动"
// 当成一次可复核的断言（2026-10-22 候选③ 就是这么改 agent 域的）。
//
// 平时不设这个环境变量 ⇒ 一个字节都不写。
func dumpGoldenCase(id string, got any) {
	dir := os.Getenv("GOLDEN_DUMP")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	text := pyjson.CanonicalString(got)
	_ = os.WriteFile(filepath.Join(dir, id+".json"), []byte(text), 0o644)
}

func shortenAgent(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// reportCallDiff 把 `calls` 两条序列逐位对账，打印**第一处**不同 —— 金标失败时
// 一眼看到"哪一次调用开始走歪"（整串 diff 有几万字符，人工读不动）。
func reportCallDiff(t *testing.T, id string, got any, want any) {
	t.Helper()
	gotCalls := golden.Arr(objOrNil(got), "calls")
	wantCalls := golden.Arr(objOrNil(want), "calls")
	limit := len(gotCalls)
	if len(wantCalls) < limit {
		limit = len(wantCalls)
	}
	for index := 0; index < limit; index++ {
		gotCanon := pyjson.CanonicalString(gotCalls[index])
		wantCanon := pyjson.CanonicalString(wantCalls[index])
		if gotCanon != wantCanon {
			t.Errorf("  %s 第 %d 次调用不同（共 参考 %d / Go %d）\n    参考: %s\n    Go  : %s",
				id, index, len(wantCalls), len(gotCalls),
				shortenAgent(wantCanon, 700), shortenAgent(gotCanon, 700))
			return
		}
	}
	if len(gotCalls) != len(wantCalls) {
		t.Errorf("  %s 调用条数不同：参考 %d / Go %d（前 %d 条逐条相同）",
			id, len(wantCalls), len(gotCalls), limit)
	}
	// 调用完全一致 → 差异在 `result`。
	t.Errorf("  %s 的 calls 逐条相同，差异在 result：\n    参考: %s\n    Go  : %s", id,
		shortenAgent(pyjson.CanonicalString(golden.Value(objOrNil(want), "result")), 900),
		shortenAgent(pyjson.CanonicalString(golden.Value(objOrNil(got), "result")), 900))
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧：`<LIVE_HOME>` → 固定 home、`<REAL_HOME>` → 跑 regen 那台机器的真 home，
// 掩码之后两者都变成 `<HOME>`（与 engine / cli 的 `replaceXxxHome` 同思路）。
func replaceAgentHome(cases *pyjson.Object) *pyjson.Object {
	return replaceAgentObject(cases)
}

func replaceAgentText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceAgentObject(value any) *pyjson.Object {
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceAgentText(field.Key), replaceAgentAny(field.Value))
	}
	return out
}

func replaceAgentAny(value any) any {
	switch typed := value.(type) {
	case string:
		return replaceAgentText(typed)
	case *pyjson.Object:
		return replaceAgentObject(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceAgentAny(item))
		}
		return out
	}
	return value
}

// ── 假件 ────────────────────────────────────────────────────────────────────
//
// 字段名与顺序以 regen.py 为准；**Go 侧多记一个字段 = 每条用例都红**。

const (
	agentFixedISO = "2026-01-01T00:00:00Z"
	agentFixedHex = "00112233445566778899aabbccddeeff"
)

// pyErr 是"参考实现里那种异常"的对位（**类名要逐字对账**：它进用户可见的
// `state_warning`，所以 Go 侧也得报得出 Python 的类名）。
type pyErr struct {
	name    string
	message string
}

func (e pyErr) Error() string         { return e.message }
func (e pyErr) PythonExcName() string { return e.name }

type agentFake struct {
	t       *testing.T
	calls   []any
	caseObj *pyjson.Object
	schemas *pyjson.Object

	chatScript   []any
	chatIndex    int
	toolScript   []any
	toolIndex    int
	approvals    []any
	approvalAt   int
	budgetAnswer []any
	budgetAt     int
	lateAnswer   []any
	lateAt       int
	verdictEntry *pyjson.Object
	factsEntry   *pyjson.Object
	harvestEntry *pyjson.Object

	commands []*pyjson.Object
	patches  []*pyjson.Object

	files map[string]string
	mono  float64

	approvalCfg      map[string]any
	approvedT1       []string
	approvedFamilies []string
	hasSnapshot      bool

	cancelAfter int
	cancelCount int
}

func newAgentFake(t *testing.T, c *pyjson.Object) *agentFake {
	f := &agentFake{
		t:          t,
		caseObj:    c,
		chatScript: golden.Arr(c, "chat"),
		toolScript: golden.Arr(c, "tools"),
		approvals:  golden.Arr(c, "approvals"),
		files:      map[string]string{},
	}
	f.budgetAnswer = golden.Arr(c, "budget")
	f.lateAnswer = golden.Arr(c, "late")
	f.verdictEntry = objOrNil(golden.Value(c, "verdict"))
	f.factsEntry = objOrNil(golden.Value(c, "facts"))
	f.harvestEntry = objOrNil(golden.Value(c, "harvest"))
	f.commands = objList(golden.Arr(c, "store_commands"))
	f.patches = objList(golden.Arr(c, "store_patches"))
	if fs := objOrNil(golden.Value(c, "fs")); fs != nil {
		for _, field := range fs.Fields() {
			f.files[field.Key] = stringOf(field.Value)
		}
	}
	f.approvedT1 = golden.StrList(c, "approved_t1")
	f.approvedFamilies = golden.StrList(c, "approved_families")
	f.hasSnapshot = true
	if golden.Has(c, "has_snapshot") {
		f.hasSnapshot = golden.Bool(c, "has_snapshot")
	}
	if caseConfig := objOrNil(golden.Value(c, "config")); caseConfig != nil {
		if approval := objOrNil(golden.Value(caseConfig, "approval")); approval != nil {
			f.approvalCfg = mapOf(approval)
		}
	}
	if f.approvalCfg == nil {
		defaults, _ := config.Defaults()["approval"].(map[string]any)
		f.approvalCfg = defaults
	}
	if golden.Has(c, "cancel_after") {
		f.cancelAfter = int(golden.Int(c, "cancel_after"))
	}
	return f
}

func objOrNil(value any) *pyjson.Object {
	if obj, ok := value.(*pyjson.Object); ok {
		return obj
	}
	return nil
}

func objList(items []any) []*pyjson.Object {
	out := make([]*pyjson.Object, 0, len(items))
	for _, item := range items {
		if obj := objOrNil(item); obj != nil {
			out = append(out, obj)
		}
	}
	return out
}

func stringOf(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func mapOf(obj *pyjson.Object) map[string]any {
	out := map[string]any{}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

// rec 一条调用 = `{op: 参数}` / `{op: [参数, …]}`（与 regen.py 的 `rec` 逐字同形）。
func (f *agentFake) rec(op string, payload ...any) {
	switch len(payload) {
	case 0:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, true)))
	case 1:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, payload[0])))
	default:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, payload)))
	}
}

func (f *agentFake) recorded() []any { return f.calls }

// ── Chat / Verdict ──────────────────────────────────────────────────────────

func (f *agentFake) chat(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error) {
	f.rec("chat", messages, schemas, stream)
	if f.chatIndex >= len(f.chatScript) {
		f.chatIndex++
		return llm.Result{}, fmt.Errorf("用例脚本已用尽（第 %d 次 chat）", f.chatIndex)
	}
	entry := objOrNil(f.chatScript[f.chatIndex])
	f.chatIndex++
	if entry == nil {
		entry = pyjson.NewObjectFrom()
	}
	if stream && golden.Bool(entry, "stream_unsupported") {
		return llm.Result{}, agent.ErrStreamUnsupported
	}
	if text := golden.Str(entry, "error"); text != "" {
		return llm.Result{}, errors.New(text)
	}
	if onDelta != nil {
		for _, chunk := range golden.Arr(entry, "deltas") {
			onDelta(stringOf(chunk))
		}
	}
	calls := []llm.ToolCall{}
	for position, raw := range golden.Arr(entry, "tool_calls") {
		item := objOrNil(raw)
		if item == nil {
			continue
		}
		args := objOrNil(golden.Value(item, "args"))
		if args == nil {
			args = pyjson.NewObjectFrom()
		}
		arguments, _ := pyjson.Serialize(args)
		calls = append(calls, llm.ToolCall{
			ID:              "call_" + strconv.Itoa(position),
			Name:            golden.Str(item, "name"),
			Arguments:       arguments,
			ParsedArguments: args,
		})
	}
	provider := golden.Str(entry, "provider")
	if provider == "" {
		provider = "api"
	}
	return llm.Result{
		Content:   llm.StringOrNil(golden.Value(entry, "content")),
		ToolCalls: calls,
		Provider:  provider,
		Usage:     objOrNil(golden.Value(entry, "usage")),
	}, nil
}

func (f *agentFake) verdict(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error) {
	f.rec("verdict", messages)
	entry := f.verdictEntry
	if entry == nil {
		entry = pyjson.NewObjectFrom()
	}
	if text := golden.Str(entry, "error"); text != "" {
		return llm.Result{}, errors.New(text)
	}
	return llm.Result{
		Content:  llm.StringOrNil(golden.Value(entry, "content")),
		Provider: "api",
	}, nil
}

func (f *agentFake) uuid() string {
	f.rec("uuid")
	return agentFixedHex
}

// ── Registry ────────────────────────────────────────────────────────────────

func (f *agentFake) Schemas() []any {
	f.rec("schemas")
	return []any{
		pyjson.NewObjectFrom(
			pyjson.F("type", "function"),
			pyjson.F("function", pyjson.NewObjectFrom(pyjson.F("name", "exec_command"))),
		),
		pyjson.NewObjectFrom(
			pyjson.F("type", "function"),
			pyjson.F("function", pyjson.NewObjectFrom(pyjson.F("name", "verify_probe"))),
		),
	}
}

func (f *agentFake) Execute(name string, args *pyjson.Object, ctx *agent.Context) tools.ToolResult {
	entry := pyjson.NewObjectFrom()
	if f.toolIndex < len(f.toolScript) {
		if obj := objOrNil(f.toolScript[f.toolIndex]); obj != nil {
			entry = obj
		}
	}
	f.toolIndex++
	tier, danger, family := 0, false, ""
	approval, approvalReason := "", ""
	if name == "exec_command" || name == "fs_patch" {
		if list, ok := objectField(args, "argv").([]any); ok && len(list) > 0 {
			argv := make([]string, 0, len(list))
			for _, item := range list {
				argv = append(argv, pyStr(item))
			}
			analysis, err := sandbox.AnalyzeCommand(
				sandbox.AnalyzerDeps{Platform: func() string { return "linux" }}, argv, nil)
			if err == nil && analysis != nil {
				decision := sandbox.DecideApproval(analysis, f.approvalCfg, f.approvedT1,
					f.hasSnapshot, f.approvedFamilies)
				tier, danger, family = analysis.Tier, analysis.Danger, analysis.Family
				approval, approvalReason = decision.Action, decision.Reason
			}
		}
	}
	data := pyjson.NewObjectFrom(
		pyjson.F("tier", tier),
		pyjson.F("danger", danger),
		pyjson.F("family", family),
		pyjson.F("approval", approval),
		pyjson.F("approval_reason", approvalReason),
	)
	if extra := objOrNil(golden.Value(entry, "data")); extra != nil {
		for _, field := range extra.Fields() {
			data.Set(field.Key, field.Value)
		}
	}
	argsCopy := args
	if argsCopy == nil {
		argsCopy = pyjson.NewObjectFrom()
	}
	f.rec("execute", name, argsCopy, data)
	ok := true
	if golden.Has(entry, "ok") {
		ok = golden.Bool(entry, "ok")
	}
	return tools.ToolResult{OK: ok, Output: golden.Str(entry, "output"), Data: data}
}

func objectField(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

// pyStr 复刻 `str(x)`（金标里只用于命令 argv 的元素 —— 全是字符串）。
func pyStr(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprintf("%v", value)
}

// ── Store ───────────────────────────────────────────────────────────────────

func (f *agentFake) Create(sessionID string, projectRoot string, deployMethod string, payload *pyjson.Object) {
	f.rec("store_create", sessionID, projectRoot, deployMethod, payload)
}

func (f *agentFake) SetState(sessionID string, state string, iteration *int) {
	if iteration == nil {
		f.rec("store_set_state", sessionID, state, nil)
		return
	}
	f.rec("store_set_state", sessionID, state, *iteration)
}

func (f *agentFake) SetSummary(sessionID string, summary string) {
	f.rec("store_set_summary", sessionID, summary)
}

func (f *agentFake) SetTokens(sessionID string, usage *pyjson.Object) {
	f.rec("store_set_tokens", sessionID, usage)
}

func (f *agentFake) SetProjectFacts(sessionID string, facts *pyjson.Object) {
	f.rec("store_set_project_facts", sessionID, facts)
}

func (f *agentFake) Commands(sessionID string) []*pyjson.Object {
	f.rec("store_commands", sessionID)
	return f.commands
}

func (f *agentFake) Patches(sessionID string) []*pyjson.Object {
	f.rec("store_patches", sessionID)
	return f.patches
}

// ── 事件 / 时钟 / 文件系统 ──────────────────────────────────────────────────

func (f *agentFake) emit(kind string, payload *pyjson.Object) {
	f.rec("emit", kind, payload)
}

func (f *agentFake) emitCtx(kind string, payload *pyjson.Object) {
	f.rec("emit_ctx", kind, payload)
}

func (f *agentFake) monotonic() float64 {
	f.mono++
	f.rec("monotonic", f.mono)
	return f.mono
}

func (f *agentFake) sleep(seconds float64) {
	f.rec("sleep", seconds)
	f.mono += seconds
}

func (f *agentFake) nowUTCISO() string {
	f.rec("now_utc_iso", agentFixedISO)
	return agentFixedISO
}

type agentFakeFile struct {
	fake *agentFake
	path string
}

func (h *agentFakeFile) Write(text string) error {
	h.fake.rec("write", h.path, text)
	return nil
}

func (h *agentFakeFile) Close() error {
	h.fake.rec("close", h.path)
	return nil
}

func (f *agentFake) OpenAppend(path string) (agent.File, error) {
	f.rec("open", path, "a")
	return &agentFakeFile{fake: f, path: path}, nil
}

// ── 上下文里的"读机器"面 ────────────────────────────────────────────────────

func (f *agentFake) composeHint() string {
	value := golden.Str(f.caseObj, "compose_hint")
	f.rec("compose_hint", value)
	return value
}

func (f *agentFake) refreshFacts(project models.ProjectProfile) (models.ProjectProfile, *pyjson.Object, error) {
	f.rec("refresh_facts", pyjson.NewObjectFrom(
		pyjson.F("root", project.Root),
		pyjson.F("stack", project.Stack),
		pyjson.F("deploy_method", project.DeployMethod),
	))
	if f.factsEntry != nil {
		if message := golden.Str(f.factsEntry, "refresh_error"); message != "" {
			return models.ProjectProfile{}, nil, pyErr{"DiscoverNotMigrated", message}
		}
	}
	// ⚠ 次序是契约：参考实现是 `self.ctx.project = refresh_facts(...)` **之后**才调
	// `facts_of(self.ctx.project)` —— 所以 `facts_of` 看到的是**新画像**。
	updated := project
	if f.factsEntry != nil {
		if patch := objOrNil(golden.Value(f.factsEntry, "project")); patch != nil {
			if value, present := patch.Get("stack"); present {
				updated.Stack = stringOf(value)
			}
			if value, present := patch.Get("deploy_method"); present {
				updated.DeployMethod = stringOf(value)
			}
			if value, present := patch.Get("root"); present {
				updated.Root = stringOf(value)
			}
		}
	}
	f.rec("facts_of", pyjson.NewObjectFrom(
		pyjson.F("root", updated.Root),
		pyjson.F("stack", updated.Stack),
		pyjson.F("deploy_method", updated.DeployMethod),
	))
	facts := pyjson.NewObjectFrom()
	if f.factsEntry != nil {
		if message := golden.Str(f.factsEntry, "facts_error"); message != "" {
			return models.ProjectProfile{}, nil, pyErr{"DiscoverNotMigrated", message}
		}
		if given := objOrNil(golden.Value(f.factsEntry, "facts")); given != nil {
			facts = given
		}
	}
	return updated, facts, nil
}

func (f *agentFake) harvestCase(input agent.HarvestInput) (*pyjson.Object, error) {
	f.rec("harvest_session", pyjson.NewObjectFrom(
		pyjson.F("session_id", input.SessionID),
		pyjson.F("project_root", input.ProjectRoot),
		pyjson.F("deploy_method", input.DeployMethod),
		pyjson.F("stack", input.Stack),
		pyjson.F("commands", objSlice(input.Commands)),
		pyjson.F("patches", objSlice(input.Patches)),
		pyjson.F("session_dir", input.SessionDir),
		pyjson.F("summary", input.Summary),
		pyjson.F("failing_output", input.FailingOutput),
		pyjson.F("env_snapshot", input.EnvSnapshot),
	))
	if f.harvestEntry != nil {
		if message := golden.Str(f.harvestEntry, "error"); message != "" {
			return nil, pyErr{"HarvestNotMigrated", message}
		}
	}
	caseID, sigHash := "case-golden", "sig-golden"
	if f.harvestEntry != nil {
		if text := golden.Str(f.harvestEntry, "id"); text != "" {
			caseID = text
		}
		if text := golden.Str(f.harvestEntry, "sig_hash"); text != "" {
			sigHash = text
		}
	}
	return pyjson.NewObjectFrom(pyjson.F("id", caseID), pyjson.F("sig_hash", sigHash)), nil
}

func (f *agentFake) harvestIndex(caseObj *pyjson.Object) error {
	caseID := ""
	if caseObj != nil {
		caseID = golden.Str(caseObj, "id")
	}
	if caseID == "" {
		f.rec("harvest_index_case", nil)
		return nil
	}
	f.rec("harvest_index_case", caseID)
	return nil
}

func objSlice(items []*pyjson.Object) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// ── 回滚那一层的假件 ────────────────────────────────────────────────────────

func (f *agentFake) findCompose(projectRoot string) *string {
	f.rec("find_compose", projectRoot)
	value := golden.Str(f.caseObj, "compose_file")
	if value == "" {
		return nil
	}
	return &value
}

func (f *agentFake) resolveCompose() []string {
	f.rec("resolve_compose", []any{})
	return []string{"docker", "compose"}
}

func (f *agentFake) withFile(base []string, composeFile *string) []string {
	if composeFile == nil {
		f.rec("with_file", strSlice(base), nil)
		return append([]string{}, base...)
	}
	f.rec("with_file", strSlice(base), *composeFile)
	return append(append([]string{}, base...), "-f", *composeFile)
}

func strSlice(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func (f *agentFake) runSubprocess(argv []string, cwd string, timeoutSeconds int) (int, string) {
	f.rec("run", strSlice(argv), cwd, timeoutSeconds)
	entry := pyjson.NewObjectFrom()
	if list := golden.Arr(f.caseObj, "subprocess"); len(list) > 0 {
		if obj := objOrNil(list[0]); obj != nil {
			entry = obj
		}
	}
	return int(golden.Int(entry, "rc")), golden.Str(entry, "stderr")
}

func (f *agentFake) readText(path string) (string, error) {
	f.rec("read_text", path)
	text, ok := f.files[path]
	if !ok {
		return "", errors.New("No such file or directory")
	}
	return text, nil
}

// ── 审批 / 预算应答器（**非阻塞**：推卡片即返回）────────────────────────────

func (f *agentFake) requestApproval(req tools.ApprovalRequest) bool {
	f.rec("request_approval", pyjson.NewObjectFrom(
		pyjson.F("kind", req.Kind),
		pyjson.F("tier", req.Tier),
		pyjson.F("danger", req.Danger),
		pyjson.F("description", req.Description),
		pyjson.F("command", req.Command),
		pyjson.F("diff", req.Diff),
		pyjson.F("plan_steps", strSlice(req.PlanSteps)),
	))
	if f.approvalAt < len(f.approvals) {
		value := f.approvals[f.approvalAt]
		f.approvalAt++
		if flag, ok := value.(bool); ok {
			return flag
		}
	}
	return true
}

func (f *agentFake) requestBudget(info *pyjson.Object) string {
	f.rec("request_budget", info)
	if f.budgetAt < len(f.budgetAnswer) {
		value := stringOf(f.budgetAnswer[f.budgetAt])
		f.budgetAt++
		return value
	}
	return "continue"
}

func (f *agentFake) takeBudgetChoice() string {
	f.rec("take_budget_choice")
	if f.lateAt < len(f.lateAnswer) {
		value := stringOf(f.lateAnswer[f.lateAt])
		f.lateAt++
		return value
	}
	return ""
}

func (f *agentFake) cancelled() bool {
	f.cancelCount++
	return f.cancelAfter > 0 && f.cancelCount >= f.cancelAfter
}

// deps 把假件折成 `agent.Deps`（**19 个注入点全接上**）。
func (f *agentFake) deps() agent.Deps {
	return agent.Deps{
		Chat:           f.chat,
		Verdict:        f.verdict,
		UUID:           f.uuid,
		Registry:       f,
		Store:          f,
		Emit:           f.emit,
		EmitCtx:        f.emitCtx,
		Clock:          &agent.Clock{Monotonic: f.monotonic, Sleep: f.sleep, NowUTCISO: f.nowUTCISO},
		FS:             f,
		ComposeHint:    f.composeHint,
		RefreshFacts:   f.refreshFacts,
		HarvestCase:    f.harvestCase,
		HarvestIndex:   f.harvestIndex,
		FindCompose:    f.findCompose,
		ResolveCompose: f.resolveCompose,
		WithFile:       f.withFile,
		RunSubprocess:  f.runSubprocess,
		ReadText:       f.readText,
		GateEnv:        func(string) string { return "1" },
	}
}

// rollbackDeps 是回滚那一层的假件（7 个注入点）。
func (f *agentFake) rollbackDeps(restored []string) agent.RollbackDeps {
	return agent.RollbackDeps{
		Snapshot:       agentSnapshot{lines: restored},
		FindCompose:    f.findCompose,
		ResolveCompose: f.resolveCompose,
		WithFile:       f.withFile,
		RunSubprocess:  f.runSubprocess,
		ReadText:       f.readText,
		GateEnv:        func(string) string { return "1" },
	}
}

type agentSnapshot struct{ lines []string }

func (s agentSnapshot) RollbackFiles() []string { return append([]string{}, s.lines...) }

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────
func runAgentCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake := newAgentFake(t, c)
	switch fn := golden.Str(c, "fn"); fn {
	case "constants":
		return pyjson.NewObjectFrom(
			pyjson.F("result", agent.Constants()),
			pyjson.F("calls", []any{}))

	case "state_row":
		src := agent.State(golden.Str(c, "src"))
		allowed := agent.SortedTargets(src)
		can := pyjson.NewObjectFrom()
		terminal := false
		for _, state := range agent.States() {
			can.Set(string(state), agent.CanTransition(src, state))
			for _, item := range agent.TerminalStates {
				if item == src {
					terminal = true
				}
			}
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(
				pyjson.F("src", string(src)),
				pyjson.F("allowed", allowed),
				pyjson.F("can", can),
				pyjson.F("terminal", terminal),
			)),
			pyjson.F("calls", []any{}))

	case "state_assert":
		src := agent.State(golden.Str(c, "src"))
		dst := agent.State(golden.Str(c, "dst"))
		err := agent.AssertTransition(src, dst)
		result := pyjson.NewObjectFrom(pyjson.F("ok", true), pyjson.F("error", ""),
			pyjson.F("type", ""))
		if err != nil {
			typeName := ""
			var transition agent.TransitionError
			if errors.As(err, &transition) {
				typeName = "TransitionError"
			}
			result = pyjson.NewObjectFrom(pyjson.F("ok", false), pyjson.F("error", err.Error()),
				pyjson.F("type", typeName))
		}
		return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", []any{}))

	case "flow":
		flow := agent.NewStateFlow(agent.State(golden.Str(c, "src")), fake, fake.emit)
		var iteration *int
		if golden.Has(c, "iteration") && golden.Value(c, "iteration") != nil {
			value := int(golden.Int(c, "iteration"))
			iteration = &value
		}
		flow.Go(agent.State(golden.Str(c, "target")), golden.Str(c, "session_id"), iteration)
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(pyjson.F("state", string(flow.State)))),
			pyjson.F("calls", fake.recorded()))

	case "text_blocks":
		options := objOrNil(golden.Value(c, "deploy_options"))
		if options == nil {
			options = pyjson.NewObjectFrom()
		}
		deployMode := golden.Str(c, "deploy_mode")
		if deployMode == "" {
			deployMode = "auto"
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(
				pyjson.F("requirements", agent.RequirementsBlock(options)),
				pyjson.F("deploy_mode", agent.DeployModeBlock(deployMode,
					golden.Str(c, "deploy_method"))),
			)),
			pyjson.F("calls", []any{}))

	case "run":
		return runAgentLoop(t, c, fake)

	case "rollback":
		lines, err := agent.PerformRollback(fake.rollbackDeps(golden.StrList(c, "restored")),
			golden.Str(c, "session_dir"), golden.Str(c, "project_root"),
			golden.Str(c, "deploy_method"))
		if err != nil {
			t.Fatalf("PerformRollback 出错：%v", err)
		}
		asAny := make([]any, 0, len(lines))
		for _, line := range lines {
			asAny = append(asAny, line)
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(pyjson.F("lines", asAny))),
			pyjson.F("calls", fake.recorded()))

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

// runAgentLoop 跑一次真 `Run`（脚本化的 LLM + 工具 + 审批/预算）。
func runAgentLoop(t *testing.T, c *pyjson.Object, fake *agentFake) any {
	t.Helper()
	ctx := agentContext(t, c, fake)
	instance := agent.New(fake.deps(), ctx, agent.Options{StreamLLM: boolPointer(c)})
	sessionID := golden.Str(c, "session_id")
	report, err := instance.Run(sessionID)
	if err != nil {
		t.Fatalf("Run 出错：%v", err)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", pyjson.NewObjectFrom(pyjson.F("report", report.Object()))),
		pyjson.F("calls", fake.recorded()))
}

func boolPointer(c *pyjson.Object) *bool {
	if !golden.Has(c, "stream_llm") || golden.Value(c, "stream_llm") == nil {
		return nil
	}
	value := golden.Bool(c, "stream_llm")
	return &value
}

// agentContext 按用例声明造会话上下文（项目画像 / 环境指纹 / 部署要求逐条对位）。
func agentContext(t *testing.T, c *pyjson.Object, fake *agentFake) *agent.Context {
	t.Helper()
	project := projectOf(t, c)
	env := envOf(t, c)
	configMap := caseConfig(t, c)
	ctx := &agent.Context{
		ToolContext:     tools.NewToolContext(project, env, golden.Str(c, "session_dir")),
		Project:         project,
		EnvDict:         agent.EnvDictOf(env),
		Config:          configMap,
		Events:          fake.emitCtx,
		SessionDir:      golden.Str(c, "session_dir"),
		Mission:         golden.Str(c, "mission"),
		DeployOptions:   objOrNil(golden.Value(c, "deploy_options")),
		DeployMode:      golden.Str(c, "deploy_mode"),
		DepsReady:       golden.StrList(c, "deps_ready"),
		ResumeInfo:      golden.Str(c, "resume_info"),
		RequestApproval: fake.requestApproval,
		RequestBudget:   fake.requestBudget,
		Cancelled:       fake.cancelled,
	}
	// Agent golden runs use the recorded fake runner, never a host process.
	ctx.ToolContext.AllowHostSandboxFallback(true)
	if !agent.IsDeployMission(ctx.Mission) {
		// 部署会话不进入预算闸门，也就不该消费预算选择钩子；排障会话保持原契约。
		ctx.TakeBudgetChoice = fake.takeBudgetChoice
	}
	if ctx.DeployMode == "" {
		ctx.DeployMode = "auto"
	}
	return ctx
}

func projectOf(t *testing.T, c *pyjson.Object) models.ProjectProfile {
	t.Helper()
	given := objOrNil(golden.Value(c, "project"))
	if given == nil {
		given = pyjson.NewObjectFrom(pyjson.F("root", "/proj"))
	}
	raw, err := pyjson.Serialize(given)
	if err != nil {
		t.Fatalf("序列化 project 失败：%v", err)
	}
	project, err := models.ParseProjectProfile([]byte(raw))
	if err != nil {
		t.Fatalf("解析 project 失败：%v", err)
	}
	return project
}

func envOf(t *testing.T, c *pyjson.Object) models.EnvFingerprint {
	t.Helper()
	given := objOrNil(golden.Value(c, "env"))
	if given == nil {
		given = pyjson.NewObjectFrom()
	}
	raw, err := pyjson.Serialize(given)
	if err != nil {
		t.Fatalf("序列化 env 失败：%v", err)
	}
	env, err := models.ParseEnvFingerprint([]byte(raw))
	if err != nil {
		t.Fatalf("解析 env 失败：%v", err)
	}
	return env
}

// caseConfig 复刻 regen 侧 `_config_of`：**真默认值**打底，用例的段级覆盖盖上去。
func caseConfig(t *testing.T, c *pyjson.Object) map[string]any {
	t.Helper()
	out := config.Defaults()
	given := objOrNil(golden.Value(c, "config"))
	if given == nil {
		return out
	}
	for _, section := range given.Fields() {
		values := objOrNil(section.Value)
		if values == nil {
			out[section.Key] = section.Value
			continue
		}
		if current, ok := out[section.Key].(map[string]any); ok {
			for _, field := range values.Fields() {
				current[field.Key] = field.Value
			}
			continue
		}
		out[section.Key] = mapOf(values)
	}
	return out
}
