// 命令：34 —— P3 第四块（`internal/agent`：Agent 主循环 + 状态机 + 回滚）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（闸门在不在生产原语上、平台原语接没接上、
// 真文件系统 / 真 SQLite / 真时钟给不给同一批结果）—— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：testdata/golden/agent/…）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p3_4/build_34.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p3_4\accept_34.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// **安全纪律（用户明令，违反 = 这一轮白干）**：
//   - 零出网：`Chat` / `Verdict` 全是**脚本化的假网关**，一次 HTTP 都不发；
//   - 零子进程：**子进程闸门关着**（`compose 探测` 因此不做，输出里 WARN 写明）；
//   - 零容器：不碰 docker / 不起任何服务；
//   - 零用户目录：真写盘那一段只写 `os.MkdirTemp` 出来的临时目录，跑完删掉。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/config"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/store"
	"deployfix/src/internal/tools"
)

var failures []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func warn(name string, detail string) {
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

// ── 金标装载（**不用 internal/golden**：它按 runtime.Caller 找仓库根，交叉编译后没有源码）──

type goldenData struct {
	cases    *pyjson.Object
	expected *pyjson.Object
}

func loadGolden(root string) *goldenData {
	read := func(name string) *pyjson.Object {
		path := filepath.Join(root, "src", "testdata", "golden", "agent", name)
		raw, err := os.ReadFile(path)
		if err != nil {
			fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", err)
			os.Exit(1)
		}
		obj, err := pyjson.DecodeObject(raw)
		if err != nil {
			fmt.Println("FAIL  解析金标:", err)
			os.Exit(1)
		}
		return obj
	}
	return &goldenData{cases: read("cases.json"), expected: read("expected.json")}
}

func (g *goldenData) expectedFor(id string) *pyjson.Object {
	bucket := objOf(valueOf(g.expected, "cases"))
	if bucket == nil {
		return nil
	}
	return objOf(valueOf(bucket, id))
}

func (g *goldenData) caseByID(id string) *pyjson.Object {
	for _, raw := range arrOf(valueOf(g.cases, "cases")) {
		item := objOf(raw)
		if item != nil && strOf(item, "id") == id {
			return item
		}
	}
	return nil
}

func valueOf(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

// replaceHomes 复刻 golden_test 的 `replaceAgentHome`（键与值都要换）。
func replaceHomes(value any) *pyjson.Object {
	obj := objOf(value)
	if obj == nil {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceHomeText(field.Key), replaceHomesAny(field.Value))
	}
	return out
}

func replaceHomeText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceHomesAny(value any) any {
	switch typed := value.(type) {
	case string:
		return replaceHomeText(typed)
	case *pyjson.Object:
		return replaceHomes(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceHomesAny(item))
		}
		return out
	}
	return value
}

func objOf(value any) *pyjson.Object {
	obj, _ := value.(*pyjson.Object)
	return obj
}

func arrOf(value any) []any {
	items, _ := value.([]any)
	return items
}

func strOf(obj *pyjson.Object, key string) string {
	text, _ := valueOf(obj, key).(string)
	return text
}

func main() {
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "agent")
	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)
	data := loadGolden(root)
	// `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位：regen 侧掩码之后两者都变成 `<HOME>`，
	// 所以这里先把**用例输入**里的两个占位符换成 `<HOME>`（键与值都要换）。
	data.cases = replaceHomes(data.cases)

	checkAssembly()
	checkGates()
	checkGoldenPure(data)
	checkGoldenRollback(data)
	checkGoldenRun(data)
	checkRealIO(data)
	checkMasking(goldenDir)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly() {
	system := agent.System(agent.SystemOptions{GateEnv: func(string) string { return "" }})
	points := []struct {
		name  string
		value any
	}{
		{"Chat", system.Chat}, {"Verdict", system.Verdict}, {"UUID", system.UUID},
		{"Registry", system.Registry}, {"Store", system.Store}, {"Emit", system.Emit},
		{"EmitCtx", system.EmitCtx}, {"Clock", system.Clock}, {"FS", system.FS},
		{"ComposeHint", system.ComposeHint}, {"RefreshFacts", system.RefreshFacts},
		{"HarvestCase", system.HarvestCase}, {"HarvestIndex", system.HarvestIndex},
		{"FindCompose", system.FindCompose}, {"ResolveCompose", system.ResolveCompose},
		{"WithFile", system.WithFile}, {"RunSubprocess", system.RunSubprocess},
		{"ReadText", system.ReadText}, {"GateEnv", system.GateEnv},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.1 生产装配逐项非 nil（agent.System）", len(missing) == 0, strings.Join(missing, "、"))
	check("①.2 注入点个数与包自报一致", len(points) == agent.InjectionPointCount(),
		"单测列 "+strconv.Itoa(len(points))+" / 包自报 "+
			strconv.Itoa(agent.InjectionPointCount()))

	rollback := agent.RollbackSystem(agent.SystemOptions{}, emptySnapshot{})
	rollbackPoints := []struct {
		name  string
		value any
	}{
		{"Snapshot", rollback.Snapshot}, {"FindCompose", rollback.FindCompose},
		{"ResolveCompose", rollback.ResolveCompose}, {"WithFile", rollback.WithFile},
		{"RunSubprocess", rollback.RunSubprocess}, {"ReadText", rollback.ReadText},
		{"GateEnv", rollback.GateEnv},
	}
	rollbackMissing := []string{}
	for _, point := range rollbackPoints {
		if point.value == nil {
			rollbackMissing = append(rollbackMissing, point.name)
		}
	}
	check("①.3 回滚那一层的 7 个注入点逐项非 nil", len(rollbackMissing) == 0,
		strings.Join(rollbackMissing, "、"))
	check("①.4 回滚注入点个数与包自报一致",
		len(rollbackPoints) == agent.RollbackInjectionPointCount(),
		"单测列 "+strconv.Itoa(len(rollbackPoints))+" / 包自报 "+
			strconv.Itoa(agent.RollbackInjectionPointCount()))

	// 逐项 drop → 必须 panic 且**点名那一个**（值类型装箱进 any 判不出 nil，所以直接置 nil）。
	drops := []struct {
		name string
		drop func(d *agent.Deps)
	}{
		{"Chat", func(d *agent.Deps) { d.Chat = nil }},
		{"Verdict", func(d *agent.Deps) { d.Verdict = nil }},
		{"UUID", func(d *agent.Deps) { d.UUID = nil }},
		{"Registry", func(d *agent.Deps) { d.Registry = nil }},
		{"Store", func(d *agent.Deps) { d.Store = nil }},
		{"Emit", func(d *agent.Deps) { d.Emit = nil }},
		{"EmitCtx", func(d *agent.Deps) { d.EmitCtx = nil }},
		{"Clock", func(d *agent.Deps) { d.Clock = nil }},
		{"FS", func(d *agent.Deps) { d.FS = nil }},
		{"ComposeHint", func(d *agent.Deps) { d.ComposeHint = nil }},
		{"RefreshFacts", func(d *agent.Deps) { d.RefreshFacts = nil }},
		{"HarvestCase", func(d *agent.Deps) { d.HarvestCase = nil }},
		{"HarvestIndex", func(d *agent.Deps) { d.HarvestIndex = nil }},
		{"FindCompose", func(d *agent.Deps) { d.FindCompose = nil }},
		{"ResolveCompose", func(d *agent.Deps) { d.ResolveCompose = nil }},
		{"WithFile", func(d *agent.Deps) { d.WithFile = nil }},
		{"RunSubprocess", func(d *agent.Deps) { d.RunSubprocess = nil }},
		{"ReadText", func(d *agent.Deps) { d.ReadText = nil }},
		{"GateEnv", func(d *agent.Deps) { d.GateEnv = nil }},
	}
	bad := []string{}
	for _, drop := range drops {
		if !panicsNaming(system, drop.drop, drop.name) {
			bad = append(bad, drop.name)
		}
	}
	check("①.5 逐项 drop 都必须点名 panic（19 项）", len(bad) == 0, strings.Join(bad, "、"))
	check("①.6 生产装配自检 SystemSmoke()", agent.SystemSmoke() == nil, "SystemSmoke 报错")
}

func panicsNaming(base agent.Deps, drop func(d *agent.Deps), want string) (ok bool) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			ok = false
			return
		}
		message := fmt.Sprint(recovered)
		ok = strings.Contains(message, want)
	}()
	broken := base
	drop(&broken)
	broken.Require()
	return false
}

type emptySnapshot struct{}

func (emptySnapshot) RollbackFiles() []string { return nil }

// linesSnapshot 按用例声明的"已备份文件"清单回放（不碰真文件系统）。
type linesSnapshot struct{ lines []string }

func (s linesSnapshot) RollbackFiles() []string { return s.lines }

// assemblyProject：装配/闸门检查只建 Deps、不真跑会话，给最小画像即可。
func assemblyProject() models.ProjectProfile {
	return models.ProjectProfile{Root: "/proj", Stack: "unknown", DeployMethod: "unknown"}
}

// ── ② 闸门 ──────────────────────────────────────────────────────────────────

func checkGates() {
	check("②.1 出网闸门与 internal/llm 逐字节相同",
		agent.EnvAllowNetwork == llm.EnvAllowNetwork,
		agent.EnvAllowNetwork+" vs "+llm.EnvAllowNetwork)
	check("②.2 子进程闸门全树同一个名字",
		agent.EnvAllowSubprocess == "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
		agent.EnvAllowSubprocess)
	check("②.3 写闸门是本层新增的同类命名",
		agent.EnvAllowWrite == "DEPLOYFIX_AGENT_ALLOW_WRITE" &&
			agent.EnvAllowWrite != "DEPLOYFIX_DEPS_ALLOW_WRITE" &&
			agent.EnvAllowWrite != "DEPLOYFIX_ENGINE_ALLOW_WRITE" &&
			agent.EnvAllowWrite != "DEPLOYFIX_INSTALL_ALLOW_WRITE",
		agent.EnvAllowWrite)

	agent.ResetSentinels()
	deps := agent.System(agent.SystemOptions{GateEnv: func(string) string { return "" }})
	ctx := &agent.Context{
		ToolContext: tools.NewToolContext(assemblyProject(), models.NewEnvFingerprint(), "/proj/s1"),
		Project:     assemblyProject(),
		EnvDict:     pyjson.NewObjectFrom(),
		Config:      map[string]any{},
		Events:      func(string, *pyjson.Object) {},
		SessionDir:  "/proj/s1",
	}
	instance := agent.New(deps, ctx, agent.Options{})
	_, err := instance.Run("s1")
	text := ""
	if err != nil {
		text = err.Error()
	}
	check("②.4 闸门关着时 Run 如实回「未执行（闸门未开…）」",
		err != nil && strings.Contains(text, "未执行（闸门未开：") &&
			strings.Contains(text, agent.EnvAllowNetwork) &&
			strings.Contains(text, agent.EnvAllowWrite) &&
			!strings.Contains(text, "LLM 网关连续失败"), text)
	rollback := agent.RollbackSystem(agent.SystemOptions{}, emptySnapshot{})
	_, rollbackErr := agent.PerformRollback(rollback, "/proj/s1", "/proj", "compose")
	check("②.5 子进程闸门关着时回滚如实回错并点名",
		rollbackErr != nil && strings.Contains(rollbackErr.Error(), agent.EnvAllowSubprocess),
		fmt.Sprint(rollbackErr))
	external, network, writes := agent.ProbeWriteSentinels()
	check("②.6 闸门全关时落痕哨兵恒 0",
		external == 0 && network == 0 && writes == 0,
		fmt.Sprintf("external=%d network=%d write=%d", external, network, writes))
}

// ── ③ 金标真机重算（纯判据）────────────────────────────────────────────────

// 用来跟金标对账的薄封装：`result` 单独比（`calls` 由重放用例自己比）。
func compareResult(label string, id string, got any, data *goldenData) {
	want := data.expectedFor(id)
	if want == nil {
		check(label+" 用例 "+id+" 在金标里存在", false, "金标里没有这条")
		return
	}
	gotCanon := pyjson.CanonicalString(got)
	wantCanon := pyjson.CanonicalString(valueOf(want, "result"))
	detail := "参考: " + shorten(wantCanon, 400) + "\n        Go  : " + shorten(gotCanon, 400)
	check(label+" "+id, gotCanon == wantCanon, detail)
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

func checkGoldenPure(data *goldenData) {
	states := agent.States()
	rows := 0
	rowBad := []string{}
	for _, src := range states {
		id := "state_row_" + string(src)
		allowed := agent.SortedTargets(src)
		can := pyjson.NewObjectFrom()
		terminal := false
		for _, state := range states {
			can.Set(string(state), agent.CanTransition(src, state))
		}
		for _, item := range agent.TerminalStates {
			if item == src {
				terminal = true
			}
		}
		got := pyjson.NewObjectFrom(
			pyjson.F("src", string(src)),
			pyjson.F("allowed", allowed),
			pyjson.F("can", can),
			pyjson.F("terminal", terminal),
		)
		want := data.expectedFor(id)
		if want == nil || pyjson.CanonicalString(got) !=
			pyjson.CanonicalString(valueOf(want, "result")) {
			rowBad = append(rowBad, string(src))
		}
		rows++
	}
	check("③.1 状态机转移表 11×11=121 格与金标逐格一致（真机重算）",
		len(rowBad) == 0, "不一致的状态："+strings.Join(rowBad, "、")+"（共 "+strconv.Itoa(rows)+" 行）")

	assertBad := []string{}
	for _, pair := range [][2]string{{"DIAGNOSE", "PLAN"}, {"INTAKE", "EXECUTE"},
		{"PLAN", "PLAN"}, {"HARVEST", "DIAGNOSE"}, {"ESCALATE", "DIAGNOSE"}} {
		src, dst := agent.State(pair[0]), agent.State(pair[1])
		result := pyjson.NewObjectFrom(pyjson.F("ok", true), pyjson.F("error", ""),
			pyjson.F("type", ""))
		if err := agent.AssertTransition(src, dst); err != nil {
			typeName := ""
			var transition agent.TransitionError
			if asTransition(err, &transition) {
				typeName = "TransitionError"
			}
			result = pyjson.NewObjectFrom(pyjson.F("ok", false), pyjson.F("error", err.Error()),
				pyjson.F("type", typeName))
		}
		id := "state_assert_" + assertID(pair[0], pair[1])
		want := data.expectedFor(id)
		if want == nil || pyjson.CanonicalString(result) !=
			pyjson.CanonicalString(valueOf(want, "result")) {
			assertBad = append(assertBad, id)
		}
	}
	check("③.2 非法转移文案（5 档，含 `非法状态转移: A → B` 逐字）",
		len(assertBad) == 0, strings.Join(assertBad, "、"))

	compareResult("③.3 常量表（控制工具 schema / NUDGE / [agent] 默认值）",
		"constants", agent.Constants(), data)

	blockBad := []string{}
	for _, id := range []string{"text_blocks_empty", "text_blocks_dir", "text_blocks_port",
		"text_blocks_both", "text_blocks_mode_container", "text_blocks_mode_local",
		"text_blocks_reuse"} {
		item := data.caseByID(id)
		if item == nil {
			blockBad = append(blockBad, id+"(缺用例)")
			continue
		}
		options := objOf(valueOf(item, "deploy_options"))
		if options == nil {
			options = pyjson.NewObjectFrom()
		}
		mode := strOf(item, "deploy_mode")
		if mode == "" {
			mode = "auto"
		}
		got := pyjson.NewObjectFrom(
			pyjson.F("requirements", agent.RequirementsBlock(options)),
			pyjson.F("deploy_mode", agent.DeployModeBlock(mode, strOf(item, "deploy_method"))),
		)
		want := data.expectedFor(id)
		if want == nil || pyjson.CanonicalString(got) !=
			pyjson.CanonicalString(valueOf(want, "result")) {
			blockBad = append(blockBad, id)
		}
	}
	check("③.4 两段「用户要求」文本块 7 档与金标逐字一致",
		len(blockBad) == 0, strings.Join(blockBad, "、"))
}

func assertID(src, dst string) string {
	switch src + "→" + dst {
	case "DIAGNOSE→PLAN":
		return "legal"
	case "INTAKE→EXECUTE":
		return "illegal"
	case "PLAN→PLAN":
		return "self"
	case "HARVEST→DIAGNOSE":
		return "terminal"
	case "ESCALATE→DIAGNOSE":
		return "back"
	}
	return src + "_" + dst
}

func asTransition(err error, target *agent.TransitionError) bool {
	typed, ok := err.(agent.TransitionError)
	if ok {
		*target = typed
	}
	return ok
}

// ── ③b 回滚（注入的假件，不真起子进程）──────────────────────────────────────

func checkGoldenRollback(data *goldenData) {
	bad := []string{}
	ids := []string{"rollback_unknown", "rollback_compose_ok", "rollback_compose_plain",
		"rollback_compose_fail", "rollback_dockerfile", "rollback_local_no_pids",
		"rollback_local_pids", "rollback_local_bad_json", "rollback_local_no_file",
		"rollback_systemd", "rollback_k8s", "rollback_helm", "rollback_script",
		"rollback_no_backup"}
	for _, id := range ids {
		item := data.caseByID(id)
		if item == nil {
			bad = append(bad, id+"(缺用例)")
			continue
		}
		deps := agent.RollbackDeps{
			Snapshot:       linesSnapshot{lines: stringList(item, "restored")},
			FindCompose:    func(string) *string { return nil },
			ResolveCompose: func() []string { return []string{"docker", "compose"} },
			WithFile: func(base []string, composeFile *string) []string {
				if composeFile == nil {
					return append([]string{}, base...)
				}
				return append(append([]string{}, base...), "-f", *composeFile)
			},
			RunSubprocess: func([]string, string, int) (int, string) { return 0, "" },
			ReadText:      func(string) (string, error) { return "", os.ErrNotExist },
			GateEnv:       func(string) string { return "1" },
		}
		if files := objOf(valueOf(item, "fs")); files != nil {
			deps.ReadText = func(path string) (string, error) {
				if value, present := files.Get(path); present {
					return fmt.Sprint(value), nil
				}
				if value, present := files.Get(filepath.Base(path)); present {
					return fmt.Sprint(value), nil
				}
				return "", os.ErrNotExist
			}
		}
		if composeFile := strOf(item, "compose_file"); composeFile != "" {
			value := composeFile
			deps.FindCompose = func(string) *string { return &value }
		}
		if list := arrOf(valueOf(item, "subprocess")); len(list) > 0 {
			entry := objOf(list[0])
			deps.RunSubprocess = func([]string, string, int) (int, string) {
				return intOf(entry, "rc"), strOf(entry, "stderr")
			}
		}
		lines, err := agent.PerformRollback(deps, strOf(item, "session_dir"),
			strOf(item, "project_root"), strOf(item, "deploy_method"))
		if err != nil {
			bad = append(bad, id+"("+err.Error()+")")
			continue
		}
		want := data.expectedFor(id)
		got := pyjson.NewObjectFrom(pyjson.F("lines", toAny(lines)))
		if want == nil || pyjson.CanonicalString(got) !=
			pyjson.CanonicalString(valueOf(want, "result")) {
			bad = append(bad, id)
		}
	}
	check("③.5 回滚 14 档过程行与金标逐条一致（含带 -f 的 compose down）",
		len(bad) == 0, strings.Join(bad, "、"))
}

func intOf(obj *pyjson.Object, key string) int {
	switch typed := valueOf(obj, key).(type) {
	case json.Number:
		value, _ := typed.Int64()
		return int(value)
	case float64:
		return int(typed)
	}
	return 0
}

func toAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// ── ③c 主循环重放（**脚本化假网关**：一次出网都没有）────────────────────────

func checkGoldenRun(data *goldenData) {
	ids := []string{"run_no_tool_twice", "run_mark_stuck_immediate",
		"run_plan_approved_then_done", "guard_tiers_one_turn",
		"run_explore_stop", "run_write_warn", "run_fix_attempts_stop",
		"run_budget_warn_only", "run_budget_ask_continue", "run_budget_ask_stop",
		"run_late_choice_close", "run_rounds_limit_continue",
		"run_llm_failure_retry_exhausted", "run_compress_then_hold",
		"run_compress_abandoned", "run_context_full", "run_tool_output_chars_default",
		"run_bringup_tool_output_chars", "run_auto_session_id", "run_facts_changed",
		"run_facts_error", "run_harvest_error", "run_harvest_ok_ids", "run_home_masked",
		"run_closure_relaxes_guards", "run_known_issue_milestone"}
	bad := []string{}
	for _, id := range ids {
		item := data.caseByID(id)
		if item == nil {
			bad = append(bad, id+"(缺用例)")
			continue
		}
		fake := newRunFake(item)
		ctx := runContext(item, fake)
		instance := agent.New(fake.deps(), ctx, agent.Options{StreamLLM: streamFlag(item)})
		report, err := instance.Run(strOf(item, "session_id"))
		if err != nil {
			bad = append(bad, id+"("+err.Error()+")")
			continue
		}
		want := data.expectedFor(id)
		if want == nil {
			bad = append(bad, id+"(无期望值)")
			continue
		}
		wantCalls := valueOf(objOf(valueOf(want, "result")), "report")
		if pyjson.CanonicalString(report.Object()) != pyjson.CanonicalString(wantCalls) {
			bad = append(bad, id+"(report)")
			continue
		}
		if pyjson.CanonicalString(toAnyOf(fake.calls)) !=
			pyjson.CanonicalString(valueOf(want, "calls")) {
			bad = append(bad, id+"(calls)")
		}
	}
	check("③.6 主循环重放（25 条：护栏/预算/压缩/终局/事实刷新，**零出网零子进程**）",
		len(bad) == 0, strings.Join(bad, "、"))
}

func toAnyOf(items []any) []any { return items }

func streamFlag(item *pyjson.Object) *bool {
	if valueOf(item, "stream_llm") == nil {
		return nil
	}
	flag := valueOf(item, "stream_llm")
	result, ok := flag.(bool)
	if !ok {
		return nil
	}
	return &result
}

func runContext(item *pyjson.Object, fake *runFake) *agent.Context {
	project := models.NewProjectProfile("/proj")
	if given := objOf(valueOf(item, "project")); given != nil {
		project = projectFrom(given)
	}
	env := models.NewEnvFingerprint()
	if given := objOf(valueOf(item, "env")); given != nil {
		raw, err := pyjson.Serialize(given)
		if err == nil {
			if parsed, err := models.ParseEnvFingerprint([]byte(raw)); err == nil {
				env = parsed
			}
		}
	}
	configMap := config.Defaults()
	if given := objOf(valueOf(item, "config")); given != nil {
		for _, section := range given.Fields() {
			values := objOf(section.Value)
			if values == nil {
				configMap[section.Key] = section.Value
				continue
			}
			if current, ok := configMap[section.Key].(map[string]any); ok {
				for _, field := range values.Fields() {
					current[field.Key] = field.Value
				}
				continue
			}
			replacement := map[string]any{}
			for _, field := range values.Fields() {
				replacement[field.Key] = field.Value
			}
			configMap[section.Key] = replacement
		}
	}
	ctx := &agent.Context{
		ToolContext:      tools.NewToolContext(project, env, strOf(item, "session_dir")),
		Project:          project,
		EnvDict:          agent.EnvDictOf(env),
		Config:           configMap,
		Events:           fake.emitCtx,
		SessionDir:       strOf(item, "session_dir"),
		Mission:          strOf(item, "mission"),
		DeployOptions:    objOf(valueOf(item, "deploy_options")),
		DeployMode:       strOf(item, "deploy_mode"),
		DepsReady:        stringList(item, "deps_ready"),
		ResumeInfo:       strOf(item, "resume_info"),
		RequestApproval:  fake.requestApproval,
		RequestBudget:    fake.requestBudget,
		TakeBudgetChoice: fake.takeBudgetChoice,
		Cancelled:        fake.cancelled,
	}
	if ctx.DeployMode == "" {
		ctx.DeployMode = "auto"
	}
	return ctx
}

func stringList(obj *pyjson.Object, key string) []string {
	out := []string{}
	for _, item := range arrOf(valueOf(obj, key)) {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

func projectFrom(given *pyjson.Object) models.ProjectProfile {
	profile := models.NewProjectProfile(fmt.Sprint(valueOf(given, "root")))
	if text, ok := valueOf(given, "stack").(string); ok {
		profile.Stack = text
	}
	if text, ok := valueOf(given, "deploy_method").(string); ok {
		profile.DeployMethod = text
	}
	if text, ok := valueOf(given, "compose_file").(string); ok {
		profile.ComposeFile = &text
	}
	if text, ok := valueOf(given, "git_url").(string); ok {
		profile.GitURL = &text
	}
	if text, ok := valueOf(given, "head_commit").(string); ok {
		profile.HeadCommit = &text
	}
	profile.Stacks = stringList(given, "stacks")
	profile.LocalSteps = stringList(given, "local_steps")
	profile.Warnings = stringList(given, "warnings")
	if text, ok := valueOf(given, "local_hint").(string); ok {
		profile.LocalHint = text
	}
	for _, raw := range arrOf(valueOf(given, "health_targets")) {
		target := objOf(raw)
		if target == nil {
			continue
		}
		item := models.NewHealthTarget()
		if text, ok := valueOf(target, "compose_service").(string); ok {
			item.ComposeService = &text
		}
		port := intOf(target, "port")
		if valueOf(target, "port") != nil {
			item.Port = &port
		}
		profile.HealthTargets = append(profile.HealthTargets, item)
	}
	return profile
}

// ── ④ 真机真 IO（真文件系统 + 真 SQLite + 真时钟；只写系统临时目录）────────────

func checkRealIO(data *goldenData) {
	dir, err := os.MkdirTemp("", "df-agent-34-")
	if err != nil {
		check("④.1 建临时目录", false, err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	check("④.1 建临时目录（系统临时目录，跑完删除）", true, "")

	item := data.caseByID("run_mark_stuck_immediate")
	if item == nil {
		check("④.2 用例 run_mark_stuck_immediate 存在", false, "金标缺这条")
		return
	}
	fake := newRunFake(item)
	sessionDir := filepath.Join(dir, "sessions", "s1")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		check("④.2 建会话目录（真机上的会话目录由引擎创建）", false, err.Error())
		return
	}
	// 生产装配：闸门开着**出网 + 写盘**，**子进程那道关着**（不真探 compose、不起 docker）。
	system := agent.System(agent.SystemOptions{
		GateEnv: func(name string) string {
			if name == agent.EnvAllowSubprocess {
				return ""
			}
			return "1"
		},
		SessionDB:  filepath.Join(dir, "sessions.db"),
		Chat:       fake.chat,
		Verdict:    fake.verdict,
		Registry:   fake,
		SessionDir: sessionDir,
	})
	// 事件总线：生产装配给的是一条空总线；这里换成假件，方便"没订阅者时也不炸"。
	system.Emit = fake.emit
	system.EmitCtx = fake.emitCtx
	warn("④.2 compose 探测未做", "子进程闸门关着（安全铁律：不真起子进程 / 不碰 docker）")

	project := models.NewProjectProfile("/proj")
	ctx := &agent.Context{
		ToolContext:      tools.NewToolContext(project, models.NewEnvFingerprint(), sessionDir),
		Project:          project,
		EnvDict:          agent.EnvDictOf(models.NewEnvFingerprint()),
		Config:           config.Defaults(),
		Events:           fake.emitCtx,
		SessionDir:       sessionDir,
		RequestApproval:  fake.requestApproval,
		RequestBudget:    fake.requestBudget,
		TakeBudgetChoice: fake.takeBudgetChoice,
		Cancelled:        fake.cancelled,
	}
	agent.ResetSentinels()
	instance := agent.New(system, ctx, agent.Options{})
	report, err := instance.Run("s1")
	if err != nil {
		check("④.3 真机跑一次会话（真文件系统 + 真 SQLite + 真时钟）", false, err.Error())
		return
	}
	check("④.3 真机跑一次会话（真文件系统 + 真 SQLite + 真时钟）",
		report.FinalState == agent.StateEscalate, string(report.FinalState))

	transcript := filepath.Join(sessionDir, "transcript.jsonl")
	raw, err := os.ReadFile(transcript)
	if err != nil {
		check("④.4 transcript.jsonl 真落盘", false, err.Error())
	} else {
		lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		want := data.expectedFor("run_mark_stuck_immediate")
		wantFirst := firstWritePayload(want)
		var parsed map[string]any
		// ⚠ 必须 `UseNumber`：默认把 `t_ms` 解成 float64，回写就变成 `0.0`（§10.4 第 158 条：
		// "值 → 文本"那一档没有跨语言等价物 —— 真解码器给什么形状就得按什么形状用）。
		decoder := json.NewDecoder(strings.NewReader(lines[0]))
		decoder.UseNumber()
		decoded := len(lines) > 0 && decoder.Decode(&parsed) == nil
		// 真机这一趟用的是**真时钟**：`ts`/`t_ms` 必然与金标里的假时钟不同，
		// 所以按"金标那一行的键序 + 其余字节"重建一行再逐字节比（`Set` 保持原位置）。
		expectedLine := ""
		if decoded && wantFirst != "" {
			if obj, err := pyjson.DecodeObject([]byte(strings.TrimRight(wantFirst, "\n"))); err == nil {
				obj.Set("ts", parsed["ts"])
				obj.Set("t_ms", parsed["t_ms"])
				if text, err := pyjson.Serialize(obj); err == nil {
					expectedLine = text + "\n"
				}
			}
		}
		check("④.4 transcript.jsonl 真落盘，首行与金标 write **逐字节一致**（只换真时钟的两个值）",
			len(lines) > 0 && expectedLine != "" && lines[0]+"\n" == expectedLine,
			"首行 "+shorten(lines[0], 200))
		_, hasTS := parsed["ts"]
		_, hasMS := parsed["t_ms"]
		check("④.5 每条轨迹都带 ts（UTC ISO）+ t_ms（真时钟）", decoded && hasTS && hasMS,
			lines[0])
	}
	if _, _, writes := agent.ProbeWriteSentinels(); writes == 0 {
		check("④.6 真写盘时落痕哨兵 +1", false, "WriteCalls 仍是 0")
	} else {
		check("④.6 真写盘时落痕哨兵 +1", true, "WriteCalls="+strconv.FormatInt(writes, 10))
	}

	db, err := store.Open(filepath.Join(dir, "sessions.db"))
	if err != nil {
		check("④.7 真 SQLite 会话库里真的有这次会话", false, err.Error())
		return
	}
	defer func() { _ = db.Close() }()
	row, err := db.Get("s1")
	ok := err == nil && row != nil
	state := ""
	if ok {
		state = fmt.Sprint(valueOf(row, "state"))
	}
	check("④.7 真 SQLite 会话库里真的有这次会话（状态 ESCALATE）",
		ok && state == "ESCALATE", "state="+state)
}

func firstWritePayload(expected *pyjson.Object) string {
	for _, raw := range arrOf(valueOf(expected, "calls")) {
		entry := objOf(raw)
		if entry == nil {
			continue
		}
		if value, present := entry.Get("write"); present {
			if list, ok := value.([]any); ok && len(list) == 2 {
				text, _ := list[1].(string)
				return text
			}
		}
	}
	return ""
}

// ── ⑤ 掩码自查 ──────────────────────────────────────────────────────────────

func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑤.1 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, err := os.UserHomeDir(); err == nil {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, err := os.Hostname(); err == nil {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("⑤.1 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("⑤.2 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
	check("⑤.3 金标里没有 32 位十六进制长串（token / 随机 id 泄漏）",
		!hasHex32(text), "")
}

func hasHex32(text string) bool {
	for index := 0; index+32 <= len(text); index++ {
		candidate := text[index : index+32]
		if isHex(candidate) && !isHexNeighbour(text, index) {
			return true
		}
	}
	return false
}

func isHex(text string) bool {
	for _, char := range text {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') && (char < 'A' || char > 'F') {
			return false
		}
	}
	return true
}

func isHexNeighbour(text string, index int) bool {
	if index > 0 && isHexRune(rune(text[index-1])) {
		return true
	}
	if index+32 < len(text) && isHexRune(rune(text[index+32])) {
		return true
	}
	return false
}

func isHexRune(char rune) bool {
	return (char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')
}
