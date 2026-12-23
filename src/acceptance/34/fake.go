package main

// `acceptance/34` 的假件（与 `internal/agent/golden_test.go` 的重放假件**同形**）：
// 假 LLM 网关（消息序列逐字进 `calls`）、假工具执行器（名字 + 参数 + 档位判定）、
// 假时钟、假文件系统、假会话库、假审批/预算应答器。
//
// 为什么在验收程序里再写一份：金标测试靠 `runtime.Caller` 定位 `testdata/`，
// **交叉编译到 Windows 之后那条路径不存在** —— 验收必须自己认 cwd 的相对路径
// （handoff/PLAYBOOK.md §2.3 的老规矩）。
//
// **一次真连接 / 一次真子进程都没有**：`Chat` 是脚本化的假网关，`RunSubprocess` 是假件。

import (
	"fmt"
	"strconv"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/config"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/tools"
)

const (
	fakeISO = "2026-01-01T00:00:00Z"
	fakeHex = "00112233445566778899aabbccddeeff"
)

type fakeErr struct {
	name    string
	message string
}

func (e fakeErr) Error() string         { return e.message }
func (e fakeErr) PythonExcName() string { return e.name }

type runFake struct {
	item *pyjson.Object

	calls []any

	chatScript []any
	chatIndex  int
	toolScript []any
	toolIndex  int
	approvals  []any
	approvalAt int
	budget     []any
	budgetAt   int
	late       []any
	lateAt     int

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

func newRunFake(item *pyjson.Object) *runFake {
	fake := &runFake{
		item:       item,
		chatScript: arrOf(valueOf(item, "chat")),
		toolScript: arrOf(valueOf(item, "tools")),
		approvals:  arrOf(valueOf(item, "approvals")),
		budget:     arrOf(valueOf(item, "budget")),
		late:       arrOf(valueOf(item, "late")),
		files:      map[string]string{},
		commands:   objectsOf(valueOf(item, "store_commands")),
		patches:    objectsOf(valueOf(item, "store_patches")),
	}
	fake.verdictEntry = objOf(valueOf(item, "verdict"))
	fake.factsEntry = objOf(valueOf(item, "facts"))
	fake.harvestEntry = objOf(valueOf(item, "harvest"))
	fake.approvedT1 = stringList(item, "approved_t1")
	fake.approvedFamilies = stringList(item, "approved_families")
	fake.hasSnapshot = true
	if valueOf(item, "has_snapshot") != nil {
		flag, _ := valueOf(item, "has_snapshot").(bool)
		fake.hasSnapshot = flag
	}
	fake.cancelAfter = intOf(item, "cancel_after")
	if fs := objOf(valueOf(item, "fs")); fs != nil {
		for _, field := range fs.Fields() {
			fake.files[field.Key] = fmt.Sprint(field.Value)
		}
	}
	fake.approvalCfg, _ = config.Defaults()["approval"].(map[string]any)
	if caseConfig := objOf(valueOf(item, "config")); caseConfig != nil {
		if approval := objOf(valueOf(caseConfig, "approval")); approval != nil {
			table := map[string]any{}
			for _, field := range approval.Fields() {
				table[field.Key] = field.Value
			}
			fake.approvalCfg = table
		}
	}
	return fake
}

func objectsOf(value any) []*pyjson.Object {
	out := []*pyjson.Object{}
	for _, raw := range arrOf(value) {
		if item := objOf(raw); item != nil {
			out = append(out, item)
		}
	}
	return out
}

func (f *runFake) rec(op string, payload ...any) {
	switch len(payload) {
	case 0:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, true)))
	case 1:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, payload[0])))
	default:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, payload)))
	}
}

func (f *runFake) chat(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error) {
	f.rec("chat", messages, schemas, stream)
	if f.chatIndex >= len(f.chatScript) {
		f.chatIndex++
		return llm.Result{}, fmt.Errorf("用例脚本已用尽（第 %d 次 chat）", f.chatIndex)
	}
	entry := objOf(f.chatScript[f.chatIndex])
	f.chatIndex++
	if entry == nil {
		entry = pyjson.NewObjectFrom()
	}
	unsupported, _ := valueOf(entry, "stream_unsupported").(bool)
	if stream && unsupported {
		return llm.Result{}, agent.ErrStreamUnsupported
	}
	if text, _ := valueOf(entry, "error").(string); text != "" {
		return llm.Result{}, fmt.Errorf("%s", text)
	}
	if onDelta != nil {
		for _, chunk := range arrOf(valueOf(entry, "deltas")) {
			onDelta(fmt.Sprint(chunk))
		}
	}
	calls := []llm.ToolCall{}
	for position, raw := range arrOf(valueOf(entry, "tool_calls")) {
		item := objOf(raw)
		if item == nil {
			continue
		}
		args := objOf(valueOf(item, "args"))
		if args == nil {
			args = pyjson.NewObjectFrom()
		}
		arguments, _ := pyjson.Serialize(args)
		calls = append(calls, llm.ToolCall{
			ID:              "call_" + strconv.Itoa(position),
			Name:            strOf(item, "name"),
			Arguments:       arguments,
			ParsedArguments: args,
		})
	}
	provider := strOf(entry, "provider")
	if provider == "" {
		provider = "api"
	}
	return llm.Result{
		Content:   llm.StringOrNil(valueOf(entry, "content")),
		ToolCalls: calls,
		Provider:  provider,
		Usage:     objOf(valueOf(entry, "usage")),
	}, nil
}

func (f *runFake) verdict(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error) {
	f.rec("verdict", messages)
	entry := f.verdictEntry
	if entry == nil {
		entry = pyjson.NewObjectFrom()
	}
	if text, _ := valueOf(entry, "error").(string); text != "" {
		return llm.Result{}, fmt.Errorf("%s", text)
	}
	return llm.Result{Content: llm.StringOrNil(valueOf(entry, "content")), Provider: "api"}, nil
}

func (f *runFake) uuid() string {
	f.rec("uuid")
	return fakeHex
}

func (f *runFake) Schemas() []any {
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

func (f *runFake) Execute(name string, args *pyjson.Object, ctx *agent.Context) tools.ToolResult {
	entry := pyjson.NewObjectFrom()
	if f.toolIndex < len(f.toolScript) {
		if item := objOf(f.toolScript[f.toolIndex]); item != nil {
			entry = item
		}
	}
	f.toolIndex++
	tier, danger, family := 0, false, ""
	approval, approvalReason := "", ""
	if name == "exec_command" || name == "fs_patch" {
		if list, ok := valueOf(args, "argv").([]any); ok && len(list) > 0 {
			argv := make([]string, 0, len(list))
			for _, item := range list {
				argv = append(argv, fmt.Sprint(item))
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
		pyjson.F("tier", tier), pyjson.F("danger", danger), pyjson.F("family", family),
		pyjson.F("approval", approval), pyjson.F("approval_reason", approvalReason))
	if extra := objOf(valueOf(entry, "data")); extra != nil {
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
	if valueOf(entry, "ok") != nil {
		ok, _ = valueOf(entry, "ok").(bool)
	}
	return tools.ToolResult{OK: ok, Output: strOf(entry, "output"), Data: data}
}

func (f *runFake) Create(sessionID string, projectRoot string, deployMethod string, payload *pyjson.Object) {
	f.rec("store_create", sessionID, projectRoot, deployMethod, payload)
}

func (f *runFake) SetState(sessionID string, state string, iteration *int) {
	if iteration == nil {
		f.rec("store_set_state", sessionID, state, nil)
		return
	}
	f.rec("store_set_state", sessionID, state, *iteration)
}

func (f *runFake) SetSummary(sessionID string, summary string) {
	f.rec("store_set_summary", sessionID, summary)
}

func (f *runFake) SetTokens(sessionID string, usage *pyjson.Object) {
	f.rec("store_set_tokens", sessionID, usage)
}

func (f *runFake) SetProjectFacts(sessionID string, facts *pyjson.Object) {
	f.rec("store_set_project_facts", sessionID, facts)
}

func (f *runFake) Commands(sessionID string) []*pyjson.Object {
	f.rec("store_commands", sessionID)
	return f.commands
}

func (f *runFake) Patches(sessionID string) []*pyjson.Object {
	f.rec("store_patches", sessionID)
	return f.patches
}

func (f *runFake) emit(kind string, payload *pyjson.Object) { f.rec("emit", kind, payload) }

func (f *runFake) emitCtx(kind string, payload *pyjson.Object) { f.rec("emit_ctx", kind, payload) }

func (f *runFake) monotonic() float64 {
	f.mono++
	f.rec("monotonic", f.mono)
	return f.mono
}

func (f *runFake) sleep(seconds float64) {
	f.rec("sleep", seconds)
	f.mono += seconds
}

func (f *runFake) nowUTCISO() string {
	f.rec("now_utc_iso", fakeISO)
	return fakeISO
}

type runFakeFile struct {
	fake *runFake
	path string
}

func (h *runFakeFile) Write(text string) error {
	h.fake.rec("write", h.path, text)
	return nil
}

func (h *runFakeFile) Close() error {
	h.fake.rec("close", h.path)
	return nil
}

func (f *runFake) OpenAppend(path string) (agent.File, error) {
	f.rec("open", path, "a")
	return &runFakeFile{fake: f, path: path}, nil
}

func (f *runFake) composeHint() string {
	value := strOf(f.item, "compose_hint")
	f.rec("compose_hint", value)
	return value
}

func (f *runFake) refreshFacts(project models.ProjectProfile) (models.ProjectProfile, *pyjson.Object, error) {
	f.rec("refresh_facts", pyjson.NewObjectFrom(
		pyjson.F("root", project.Root), pyjson.F("stack", project.Stack),
		pyjson.F("deploy_method", project.DeployMethod)))
	if f.factsEntry != nil {
		if message, _ := valueOf(f.factsEntry, "refresh_error").(string); message != "" {
			return models.ProjectProfile{}, nil, fakeErr{"DiscoverNotMigrated", message}
		}
	}
	updated := project
	if f.factsEntry != nil {
		if patch := objOf(valueOf(f.factsEntry, "project")); patch != nil {
			if text, ok := valueOf(patch, "stack").(string); ok {
				updated.Stack = text
			}
			if text, ok := valueOf(patch, "deploy_method").(string); ok {
				updated.DeployMethod = text
			}
			if text, ok := valueOf(patch, "root").(string); ok {
				updated.Root = text
			}
		}
	}
	f.rec("facts_of", pyjson.NewObjectFrom(
		pyjson.F("root", updated.Root), pyjson.F("stack", updated.Stack),
		pyjson.F("deploy_method", updated.DeployMethod)))
	facts := pyjson.NewObjectFrom()
	if f.factsEntry != nil {
		if message, _ := valueOf(f.factsEntry, "facts_error").(string); message != "" {
			return models.ProjectProfile{}, nil, fakeErr{"DiscoverNotMigrated", message}
		}
		if given := objOf(valueOf(f.factsEntry, "facts")); given != nil {
			facts = given
		}
	}
	return updated, facts, nil
}

func (f *runFake) harvestCase(input agent.HarvestInput) (*pyjson.Object, error) {
	commands := []any{}
	for _, item := range input.Commands {
		commands = append(commands, item)
	}
	patches := []any{}
	for _, item := range input.Patches {
		patches = append(patches, item)
	}
	f.rec("harvest_session", pyjson.NewObjectFrom(
		pyjson.F("session_id", input.SessionID),
		pyjson.F("project_root", input.ProjectRoot),
		pyjson.F("deploy_method", input.DeployMethod),
		pyjson.F("stack", input.Stack),
		pyjson.F("commands", commands),
		pyjson.F("patches", patches),
		pyjson.F("session_dir", input.SessionDir),
		pyjson.F("summary", input.Summary),
		pyjson.F("failing_output", input.FailingOutput),
		pyjson.F("env_snapshot", input.EnvSnapshot),
	))
	if f.harvestEntry != nil {
		if message, _ := valueOf(f.harvestEntry, "error").(string); message != "" {
			return nil, fakeErr{"HarvestNotMigrated", message}
		}
	}
	caseID, sigHash := "case-golden", "sig-golden"
	if f.harvestEntry != nil {
		if text, ok := valueOf(f.harvestEntry, "id").(string); ok && text != "" {
			caseID = text
		}
		if text, ok := valueOf(f.harvestEntry, "sig_hash").(string); ok && text != "" {
			sigHash = text
		}
	}
	return pyjson.NewObjectFrom(pyjson.F("id", caseID), pyjson.F("sig_hash", sigHash)), nil
}

func (f *runFake) harvestIndex(caseObj *pyjson.Object) error {
	caseID := ""
	if caseObj != nil {
		caseID = strOf(caseObj, "id")
	}
	if caseID == "" {
		f.rec("harvest_index_case", nil)
		return nil
	}
	f.rec("harvest_index_case", caseID)
	return nil
}

func (f *runFake) findCompose(projectRoot string) *string {
	f.rec("find_compose", projectRoot)
	value := strOf(f.item, "compose_file")
	if value == "" {
		return nil
	}
	return &value
}

func (f *runFake) resolveCompose() []string {
	f.rec("resolve_compose", []any{})
	return []string{"docker", "compose"}
}

func (f *runFake) withFile(base []string, composeFile *string) []string {
	items := make([]any, 0, len(base))
	for _, item := range base {
		items = append(items, item)
	}
	if composeFile == nil {
		f.rec("with_file", items, nil)
		return append([]string{}, base...)
	}
	f.rec("with_file", items, *composeFile)
	return append(append([]string{}, base...), "-f", *composeFile)
}

func (f *runFake) runSubprocess(argv []string, cwd string, timeoutSeconds int) (int, string) {
	items := make([]any, 0, len(argv))
	for _, item := range argv {
		items = append(items, item)
	}
	f.rec("run", items, cwd, timeoutSeconds)
	entry := pyjson.NewObjectFrom()
	if list := arrOf(valueOf(f.item, "subprocess")); len(list) > 0 {
		if obj := objOf(list[0]); obj != nil {
			entry = obj
		}
	}
	return intOf(entry, "rc"), strOf(entry, "stderr")
}

func (f *runFake) readText(path string) (string, error) {
	f.rec("read_text", path)
	text, ok := f.files[path]
	if !ok {
		return "", fmt.Errorf("No such file or directory")
	}
	return text, nil
}

func (f *runFake) requestApproval(req tools.ApprovalRequest) bool {
	steps := make([]any, 0, len(req.PlanSteps))
	for _, item := range req.PlanSteps {
		steps = append(steps, item)
	}
	f.rec("request_approval", pyjson.NewObjectFrom(
		pyjson.F("kind", req.Kind), pyjson.F("tier", req.Tier), pyjson.F("danger", req.Danger),
		pyjson.F("description", req.Description), pyjson.F("command", req.Command),
		pyjson.F("diff", req.Diff), pyjson.F("plan_steps", steps)))
	if f.approvalAt < len(f.approvals) {
		value := f.approvals[f.approvalAt]
		f.approvalAt++
		if flag, ok := value.(bool); ok {
			return flag
		}
	}
	return true
}

func (f *runFake) requestBudget(info *pyjson.Object) string {
	f.rec("request_budget", info)
	if f.budgetAt < len(f.budget) {
		value := fmt.Sprint(f.budget[f.budgetAt])
		f.budgetAt++
		return value
	}
	return "continue"
}

func (f *runFake) takeBudgetChoice() string {
	f.rec("take_budget_choice")
	if f.lateAt < len(f.late) {
		value := fmt.Sprint(f.late[f.lateAt])
		f.lateAt++
		return value
	}
	return ""
}

func (f *runFake) cancelled() bool {
	f.cancelCount++
	return f.cancelAfter > 0 && f.cancelCount >= f.cancelAfter
}

func (f *runFake) deps() agent.Deps {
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
