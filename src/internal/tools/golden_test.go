package tools_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/tools"
)

// `tools/{ctx,registry,builtin}.py` 金标重放（P2 第二十块）。
//
// 这一层冻的是**Agent 与 LLM 之间的全部契约**：
//   - 14 个工具的名字 / 描述 / 参数 JSON Schema / 注册顺序（`default_names` / `default_schemas`）；
//   - 证据优先截断（`tail_*`，含"命中标记时保留异常处上下文 + 末尾"与省略字符数）；
//   - `log_index` 同源编号（`runio_*`）；
//   - 执行类工具的**全部前置判定**（`exec_*`）：形态归一化 / 操作符拒绝 / 畸形路径 /
//     cwd 严格限定 / T0–T3 分级与审批 / `sudo` 直接拒 / 自定义 `fs_patch` 的 T1 审批 /
//     diff 正文 / 后台启动 / 审计落库 / `suspect_success`。
//
// **注入面**（与 regen 侧一一对应）：假文件树（读**写**两面 + `rglob`）、假 `run_text`
// （`logs_fetch`：argv + cwd + 秒超时逐字进 `calls`）、假 streaming runner 与假后台启动器
// （`exec_command`：argv + cwd + env 增量 + stdio 标记逐字进 `calls`）、假 os.environ /
// 假工具链注入 / 假 compose 命令 / 假时钟 / 假 uuid / 假 `procs.record` / 假 HTTP opener。
//
// **一次真子进程、一次真连接、一次真写盘、一次真读这台机器的盘都没有** ——
// 生产的三个原语（`Runner` / `BgLauncher` / `HTTP`）自己挂闸门，由 `assembly_test.go`
// 的哨兵单测单独钉（`ExternalCalls()==0` / `NetworkCalls()==0`）。
func TestGoldenTools(t *testing.T) {
	cases, expected, err := golden.Load("tools")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	// cases.json 里有 `<LIVE_HOME>` 占位符（"掩码真的被喂过一次"那条，§10.4 第 124 条）：
	// Go 侧把它换成**同样的掩码后形态** `<HOME>`，两侧比的是"掩码之后"的文本。
	cases = liveHomePlaceholder(t, cases)
	allowed, err := golden.LoadAllowed("tools")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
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
		got := runToolsCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && !toolsIsError(got) {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错：%s", id, reason.Reason,
					pyjson.CanonicalString(got))
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n%s", id, toolsDiffRegion(wantCanon, gotCanon))
		}
	}
	if seen != 168 {
		t.Errorf("金标里共有 168 条用例，实际遍历到 %d 条", seen)
	}
}

// liveHomePlaceholder 把 `<LIVE_HOME>` 换成 `<HOME>` —— 与 regen 侧掩码之后的形态一致，
// 于是两侧比的是"掩码之后"的文本（§10.4 第 124 条）。用例里的 home 也跟着变成 `<HOME>`。
func liveHomePlaceholder(t *testing.T, cases *pyjson.Object) *pyjson.Object {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(golden.Dir("tools"), "cases.json"))
	if err != nil {
		t.Fatalf("读 cases.json 失败：%v", err)
	}
	raw = bytes.ReplaceAll(raw, []byte("<LIVE_HOME>"), []byte(liveHome))
	obj, err := pyjson.DecodeObject(raw)
	if err != nil {
		t.Fatalf("解析 cases.json 失败：%v", err)
	}
	_ = cases
	return obj
}

// liveHome 是 Go 侧假装的那台机器的 home（regen 侧把 `<LIVE_HOME>` 换成真 home 再掩码，
// Go 侧换成这个假值，**最后同样施加一次掩码** → 两侧比的都是"掩码之后"的文本）。
const liveHome = "/home/tester"

// maskHome 复刻 regen 侧 `_mask_obj` 与 `<HOME>` 有关的那一半（其它敏感值本域不出现）。
func maskHome(value any) any {
	switch typed := value.(type) {
	case *pyjson.Object:
		out := pyjson.NewObjectFrom()
		for _, field := range typed.Fields() {
			out.Set(maskText(field.Key), maskHome(field.Value))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, maskHome(item))
		}
		return out
	case string:
		return maskText(typed)
	default:
		return value
	}
}

func maskText(text string) string {
	return strings.ReplaceAll(text, liveHome, "<HOME>")
}

// schemasWithOrder 是 `default_schemas` 那条用例的结果形状（schema 数组 + **键序**）。
//
// 键序必须编码成数组里的字符串：`expected.json` 是 `sort_keys=True` 写的，
// 对象键序在金标文件里已经丢了（§10.4 第 107 条）。
func schemasWithOrder() *pyjson.Object {
	schemas := tools.DefaultRegistry().Schemas()
	order := []any{}
	for _, item := range schemas {
		schema := golden.Obj(item)
		fn := golden.Obj(golden.Value(schema, "function"))
		order = append(order, []any{anyStrings(fieldKeys(schema)), anyStrings(fieldKeys(fn))})
	}
	return pyjson.NewObjectFrom(pyjson.F("schemas", schemas), pyjson.F("order", order))
}

// TestDefaultSchemasKeepKeyOrder 键序**也是契约**（`CanonicalString` 会把它抹平，
// 所以金标那条用例里另存了一份 `order`；同 docs §10.4 第 49/107 条）。
func TestDefaultSchemasKeepKeyOrder(t *testing.T) {
	_, expected, err := golden.Load("tools")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	wantRow := golden.Obj(golden.Value(golden.Obj(golden.Value(expected, "cases")), "default_schemas"))
	if wantRow == nil {
		t.Fatal("金标里没有 default_schemas")
	}
	wantResult := golden.Obj(golden.Value(wantRow, "result"))
	if wantResult == nil {
		t.Fatal("default_schemas 结果不是对象")
	}
	got := schemasWithOrder()
	wantOrder := golden.Arr(wantResult, "order")
	gotOrder := golden.Arr(got, "order")
	if len(wantOrder) != 14 {
		t.Fatalf("金标里的工具数不是 14：%d", len(wantOrder))
	}
	if pyjson.CanonicalString(gotOrder) != pyjson.CanonicalString(wantOrder) {
		t.Errorf("schema 键序与参考实现不一致\n  参考: %s\n  Go  : %s",
			pyjson.CanonicalString(wantOrder), pyjson.CanonicalString(gotOrder))
	}
}

// TestToolsConstants 常量表也是契约（截断比例 / 证据正则 / 工具名正则 / 跳过目录）。
func TestToolsConstants(t *testing.T) {
	_, expected, err := golden.Load("tools")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	wantRow := golden.Obj(golden.Value(golden.Obj(golden.Value(expected, "cases")), "constants"))
	if wantRow == nil {
		t.Fatal("金标里没有 constants")
	}
	want := golden.Obj(golden.Value(wantRow, "result"))
	if want == nil {
		t.Fatal("constants 结果不是对象")
	}
	got := toolsConstants()
	for _, field := range want.Fields() {
		value, present := got[field.Key]
		if !present {
			t.Errorf("常量表缺了 %s（金标里有）", field.Key)
			continue
		}
		if pyjson.CanonicalString(value) != pyjson.CanonicalString(field.Value) {
			t.Errorf("常量 %s 与参考实现不一致\n  参考: %s\n  Go  : %s", field.Key,
				pyjson.CanonicalString(field.Value), pyjson.CanonicalString(value))
		}
	}
	if len(got) != len(want.Fields()) {
		t.Errorf("常量表的键数不一致：got %d want %d", len(got), len(want.Fields()))
	}
}

func toolsConstants() map[string]any {
	context := tools.NewToolContext(models.NewProjectProfile("/proj"), models.NewEnvFingerprint(), "/s")
	return map[string]any{
		"max_output":           tools.MaxOutput,
		"max_tool_output":      tools.MaxToolOutput,
		"evidence_re":          tools.EvidenceRE.String(),
		"tool_name_re":         tools.ToolNamePattern(),
		"tool_output_chars":    context.ToolOutputChars,
		"log_tail_lines":       context.LogTailLines,
		"approval_timeout_s":   context.ApprovalTimeoutS,
		"verify_write_methods": tools.VerifyWriteMethods,
		"tail_marker_context":  tools.TailMarkerContext,
		"tail_head_ratio":      tools.TailHeadRatio,
		"tail_tail_ratio":      tools.TailTailRatio,
		"readfile_head_ratio":  tools.ReadFileHeadRatio,
		"search_line_chars":    tools.SearchLineChars,
		"search_skip_parts":    tools.SearchSkipParts,
	}
}

// ── 逐条用例分发（与 regen 的 `DISPATCH` 一一对应）──────────────────────────

func runToolsCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fake := newToolsFake(t, c)
	result := dispatchTools(t, fake, c)
	return pyjson.NewObjectFrom(
		pyjson.F("result", maskHome(result)),
		pyjson.F("calls", maskHome(fake.callsAny())),
	)
}

func dispatchTools(t *testing.T, fake *toolsFake, c *pyjson.Object) any {
	t.Helper()
	switch fn := golden.Str(c, "fn"); fn {
	case "constants", "default_schemas":
		// 这两条由各自的单测逐字段比（金标比对会把键序抹平），这里只回同一份数据。
		if fn == "constants" {
			return toolsConstants()
		}
		return schemasWithOrder()
	case "default_names":
		return pyjson.NewObjectFrom(
			pyjson.F("with_kb", anyStrings(tools.DefaultRegistry().Names())),
			pyjson.F("without_kb", anyStrings(tools.DefaultRegistryWithoutKB().Names())),
		)
	case "registry":
		return registryCase(t, fake, c)
	case "register_reject":
		return registerRejectCase(t, c)
	case "runio":
		return runioCase(t, fake, c)
	case "tail":
		limit := int(golden.Int(c, "limit"))
		if limit == 0 {
			limit = tools.MaxToolOutput
		}
		return pyjson.NewObjectFrom(pyjson.F("text", tools.Tail(partsText(c, "text"), limit)))
	case "resolve_path":
		ctx := fake.context(c)
		path, ok := tools.ResolveProjectPath(fake.deps(), ctx, golden.Str(c, "raw"))
		if !ok {
			return pyjson.NewObjectFrom(pyjson.F("path", nil))
		}
		return pyjson.NewObjectFrom(pyjson.F("path", path))
	case "read_file":
		return fake.resultObject(tools.ReadFile(fake.deps(), argsOf(c), fake.context(c)))
	case "list_dir":
		return fake.resultObject(tools.ListDir(fake.deps(), argsOf(c), fake.context(c)))
	case "search":
		return fake.resultObject(tools.Search(fake.deps(), argsOf(c), fake.context(c)))
	case "env_info":
		return fake.resultObject(tools.EnvironmentInfo(fake.deps(), argsOf(c), fake.context(c)))
	case "logs_fetch":
		return fake.resultObject(tools.LogsFetch(fake.deps(), argsOf(c), fake.context(c)))
	case "exec_command":
		return execCase(t, fake, c)
	case "fs_patch":
		return fake.resultObject(tools.FsPatch(fake.deps(), argsOf(c), fake.context(c)))
	case "known_issue_lookup":
		return fake.resultObject(tools.KnownIssueLookup(fake.deps(), argsOf(c), fake.context(c)))
	case "http_probe":
		fake.httpURL = normalizeURL(golden.Str(argsOf(c), "url"))
		return fake.resultObject(tools.HTTPProbe(fake.deps(), argsOf(c), fake.context(c)))
	case "verify_probe":
		return verifyProbeCase(t, fake, c)
	case "wait_service_ready":
		return fake.resultObject(runToolViaRegistry(t, fake, "wait_service_ready", c))
	case "service_events":
		return fake.resultObject(runToolViaRegistry(t, fake, "service_events", c))
	case "env_plan":
		return fake.resultObject(runToolViaRegistry(t, fake, "env_plan", c))
	case "kb_search":
		return fake.resultObject(runToolViaRegistry(t, fake, "kb_search", c))
	}
	t.Fatalf("未知 fn：%s", golden.Str(c, "fn"))
	return nil
}

// runToolViaRegistry 走**真调用路径**（`DefaultRegistry()` 里的那个处理器 + `registry.Execute`）
// —— 于是"工具实现抛异常 → `ok=false` + `工具 X 执行异常: <类名>: <正文>`"这一条被冻住，
// 而且"`defaults.go` 里的处理器被换成桩/换错"也**当场红**（与 regen 的 `_run_tool` 同一条路）。
func runToolViaRegistry(t *testing.T, fake *toolsFake, name string, c *pyjson.Object) tools.ToolResult {
	t.Helper()
	registry := tools.DefaultRegistry()
	if _, present := registry.Get(name); !present {
		t.Fatalf("%s 没注册（名字是给 LLM 的契约，不许消失）", name)
	}
	return registry.Execute(fake.deps(), name, argsOf(c), fake.context(c))
}

// verifyProbeCase 与 `runToolViaRegistry` 同一手法，外加 `approved_t1` 的投影。
func verifyProbeCase(t *testing.T, fake *toolsFake, c *pyjson.Object) any {
	t.Helper()
	registry := tools.DefaultRegistry()
	if _, present := registry.Get("verify_probe"); !present {
		t.Fatal("verify_probe 没注册")
	}
	ctx := fake.context(c)
	result := registry.Execute(fake.deps(), "verify_probe", argsOf(c), ctx)
	approved := []any{}
	for _, key := range sortedKeysOf(ctx.ApprovedT1) {
		approved = append(approved, key)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("row", fake.resultObject(result)),
		pyjson.F("approved_t1", approved),
	)
}

func registryCase(t *testing.T, fake *toolsFake, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	registry := tools.NewToolRegistry()
	mustRegister(t, registry, tools.ToolSpec{Name: "alpha", Description: "A",
		Parameters: pyjson.NewObjectFrom(pyjson.F("type", "object")),
		Handler: func(deps tools.Deps, args *pyjson.Object, ctx *tools.ToolContext) tools.ToolResult {
			return tools.ToolResult{OK: true, Output: "keys:" + strings.Join(objectKeys(args), ","),
				Data: pyjson.NewObjectFrom(pyjson.F("n", len(objectKeys(args))))}
		}})
	mustRegister(t, registry, tools.ToolSpec{Name: "beta", Description: "B",
		Parameters: pyjson.NewObjectFrom(pyjson.F("type", "object"), pyjson.F("properties", pyjson.NewObjectFrom())),
		Handler: func(deps tools.Deps, args *pyjson.Object, ctx *tools.ToolContext) tools.ToolResult {
			panic(tools.PyError{Name: "ValueError", Msg: "boom"})
		}})
	mustRegister(t, registry, tools.ToolSpec{Name: "gamma", Description: "C",
		Parameters: pyjson.NewObjectFrom(pyjson.F("type", "object")),
		Handler: func(deps tools.Deps, args *pyjson.Object, ctx *tools.ToolContext) tools.ToolResult {
			keys := objectKeys(args)
			return tools.ToolResult{OK: true, Output: "keys:" + strings.Join(keys, ","),
				Data: pyjson.NewObjectFrom(pyjson.F("n", len(keys)))}
		}})
	ctx := fake.context(c)
	rows := []any{}
	for _, raw := range golden.Arr(c, "exec") {
		call := golden.Obj(raw)
		args := golden.Obj(golden.Value(call, "args"))
		rows = append(rows, fake.resultObject(registry.Execute(fake.deps(),
			golden.Str(call, "name"), args, ctx)))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("names", anyStrings(registry.Names())),
		pyjson.F("rows", rows),
	)
}

func registerRejectCase(t *testing.T, c *pyjson.Object) []any {
	t.Helper()
	registry := tools.NewToolRegistry()
	out := []any{}
	for _, raw := range golden.Arr(c, "names") {
		name, _ := raw.(string)
		err := registry.Register(tools.ToolSpec{Name: name, Description: "x",
			Parameters: pyjson.NewObjectFrom(pyjson.F("type", "object")),
			Handler: func(deps tools.Deps, args *pyjson.Object,
				ctx *tools.ToolContext) tools.ToolResult {
				return tools.ToolResult{OK: true}
			}})
		row := pyjson.NewObjectFrom(pyjson.F("name", name))
		if err != nil {
			row.Set("error", "<EXC>: "+err.Error())
		} else {
			row.Set("error", nil)
		}
		out = append(out, row)
	}
	return out
}

func runioCase(t *testing.T, fake *toolsFake, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	io := tools.NewRunIO(golden.Str(c, "session_dir"), int(golden.Int(c, "index")))
	rows := []any{}
	for _, raw := range golden.Arr(c, "writes") {
		call := golden.Obj(raw)
		out, errPath, err := io.Write(fake.deps(), golden.Str(call, "kind"),
			golden.StrList(call, "argv"), int(golden.Int(call, "rc")),
			golden.Str(call, "stdout"), golden.Str(call, "stderr"))
		if err != nil {
			t.Fatalf("RunIO.Write 失败：%v", err)
		}
		rows = append(rows, pyjson.NewObjectFrom(
			pyjson.F("out", out), pyjson.F("err", errPath), pyjson.F("index", tools.IndexOf(out))))
	}
	for _, raw := range golden.Arr(c, "index_of") {
		text, _ := raw.(string)
		rows = append(rows, pyjson.NewObjectFrom(
			pyjson.F("index_of", text), pyjson.F("index", tools.IndexOf(text))))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("index", io.ToolIndex),
		pyjson.F("counter", io.Counter),
		pyjson.F("rows", rows),
	)
}

func execCase(t *testing.T, fake *toolsFake, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	seq := golden.Arr(c, "seq")
	if len(seq) == 0 {
		return fake.resultObject(tools.ExecCommand(fake.deps(), argsOf(c), fake.context(c)))
	}
	ctx := fake.context(c)
	rows := []any{}
	for _, raw := range seq {
		rows = append(rows, fake.resultObject(tools.ExecCommand(fake.deps(), golden.Obj(raw), ctx)))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("rows", rows),
		pyjson.F("approved_t1", sortedKeysOf(ctx.ApprovedT1)),
		pyjson.F("approved_families", sortedKeysOf(ctx.ApprovedFamilies)),
	)
}

func sortedKeysOf(table map[string]bool) []any {
	keys := make([]string, 0, len(table))
	for key := range table {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return anyStrings(keys)
}

func mustRegister(t *testing.T, registry *tools.ToolRegistry, spec tools.ToolSpec) {
	t.Helper()
	if err := registry.Register(spec); err != nil {
		t.Fatalf("注册 %s 失败：%v", spec.Name, err)
	}
}

// ── 假件 ────────────────────────────────────────────────────────────────────

type toolsFake struct {
	files      map[string]string
	order      []string
	dirs       map[string]bool
	binary     map[string][]byte
	bytesRaise map[string]bool
	projectRaw string
	envRaw     string
	environ    map[string]string
	toolchain  map[string]string
	compose    []string
	runs       map[string]runSpec
	runRaise   map[string]string
	popen      map[string]popenSpec
	popenRaise map[string]string
	httpSpec   map[string]httpSpec
	httpRaise  map[string]string
	httpURL    string
	home       string
	now        int64
	uuid       string
	platform   string
	answer     bool
	calls      []*pyjson.Object
	// P2 第二十一块：四个"卡在未迁模块上"的工具换真实现之后的注入面。
	verifyResults map[string]verifyResultSpec
	verifyRaise   map[string]bool
	clusterPlan   *pyjson.Object
	clusterRaise  bool
	toolPlans     map[string]toolPlanSpec
	resolveRaise  bool
	bgPids        []int
	// P2 第二十四块：`kb_search` 接上 `internal/kb` 之后的注入面。
	kbSpec        *pyjson.Object
	kbRaise       string
	kbIssues      []*pyjson.Object
	kbIssuesRaise string
}

// verifyResultSpec 是假 verify 策略的返回值（`regen` 的 `verify_results`）。
type verifyResultSpec struct {
	ok    bool
	lines []string
}

// toolPlanSpec 是假 `toolchain.Plan`（`_env_plan` 只读 title/kind/detail/notes）。
type toolPlanSpec struct {
	title  string
	kind   string
	detail string
	notes  []string
}

type runSpec struct {
	rc             int
	stdout, stderr string
}

type popenSpec struct {
	rc      int
	lines   []string
	pid     int
	timeout bool
}

type httpSpec struct {
	status      int
	errorStatus int
	headers     [][2]string
	body        []byte
}

func newToolsFake(t *testing.T, c *pyjson.Object) *toolsFake {
	t.Helper()
	fake := &toolsFake{
		files: map[string]string{}, dirs: map[string]bool{}, binary: map[string][]byte{},
		bytesRaise: map[string]bool{}, environ: map[string]string{},
		toolchain: map[string]string{}, runs: map[string]runSpec{}, runRaise: map[string]string{},
		popen: map[string]popenSpec{}, popenRaise: map[string]string{},
		httpSpec: map[string]httpSpec{}, httpRaise: map[string]string{},
		home: golden.Str(c, "home"), now: int64(golden.Int(c, "now")),
		uuid: golden.Str(c, "uuid"), platform: golden.Str(c, "platform"),
		answer:        !golden.Has(c, "approval") || golden.Bool(c, "approval"),
		verifyResults: map[string]verifyResultSpec{}, verifyRaise: map[string]bool{},
		toolPlans: map[string]toolPlanSpec{},
	}
	if table := golden.Obj(golden.Value(c, "verify_results")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			spec := verifyResultSpec{ok: golden.Bool(row, "ok")}
			for _, item := range golden.Arr(row, "lines") {
				if text, ok := item.(string); ok {
					spec.lines = append(spec.lines, text)
				}
			}
			fake.verifyResults[field.Key] = spec
		}
	}
	if table := golden.Obj(golden.Value(c, "verify_raise")); table != nil {
		for _, field := range table.Fields() {
			fake.verifyRaise[field.Key] = true
		}
	}
	fake.clusterPlan = golden.Obj(golden.Value(c, "cluster_plan"))
	fake.clusterRaise = golden.Str(c, "cluster_raise") != ""
	if table := golden.Obj(golden.Value(c, "tool_plans")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			spec := toolPlanSpec{title: golden.Str(row, "title"), kind: golden.Str(row, "kind"),
				detail: golden.Str(row, "detail")}
			for _, item := range golden.Arr(row, "notes") {
				if text, ok := item.(string); ok {
					spec.notes = append(spec.notes, text)
				}
			}
			fake.toolPlans[field.Key] = spec
		}
	}
	fake.resolveRaise = golden.Str(c, "resolve_raise") != ""
	fake.kbSpec = golden.Obj(golden.Value(c, "kb"))
	fake.kbRaise = golden.Str(c, "kb_raise")
	fake.kbIssuesRaise = golden.Str(c, "kb_issues_raise")
	for _, raw := range golden.Arr(c, "kb_issues") {
		if row := golden.Obj(raw); row != nil {
			fake.kbIssues = append(fake.kbIssues, row)
		}
	}
	for _, raw := range golden.Arr(c, "bg_pids") {
		if number, ok := raw.(json.Number); ok {
			if parsed, err := number.Int64(); err == nil {
				fake.bgPids = append(fake.bgPids, int(parsed))
			}
		}
	}
	if fake.home == "" {
		fake.home = "/home/tester"
	}
	if fake.now == 0 {
		fake.now = 1700000000
	}
	if fake.uuid == "" {
		fake.uuid = "abcdef"
	}
	if len(fake.uuid) > 6 {
		// 参考实现是 `uuid4().hex[:6]` —— 只有**前六位**进文件名。
		fake.uuid = fake.uuid[:6]
	}
	if fake.platform == "" {
		fake.platform = "linux"
	}
	fake.compose = golden.StrList(c, "compose_base")
	if len(fake.compose) == 0 {
		fake.compose = []string{"docker", "compose"}
	}
	if text := golden.Str(c, "project"); text != "" {
		fake.projectRaw = text
	}
	if obj := golden.Obj(golden.Value(c, "project")); obj != nil {
		fake.projectRaw = pyjsonMust(t, obj)
	}
	if obj := golden.Obj(golden.Value(c, "envfp")); obj != nil {
		fake.envRaw = pyjsonMust(t, obj)
	}
	if table := golden.Obj(golden.Value(c, "fs")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.addFile(field.Key, text)
		}
	}
	if table := golden.Obj(golden.Value(c, "fs_parts")); table != nil {
		for _, field := range table.Fields() {
			fake.addFile(field.Key, expandParts(field.Value.([]any)))
		}
	}
	if table := golden.Obj(golden.Value(c, "bins")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.addFile(field.Key, "")
			fake.binary[field.Key] = mustHex(t, text)
		}
	}
	for _, raw := range golden.Arr(c, "dirs") {
		if text, ok := raw.(string); ok {
			fake.dirs[text] = true
		}
	}
	if table := golden.Obj(golden.Value(c, "bytes_raise")); table != nil {
		for _, field := range table.Fields() {
			fake.bytesRaise[field.Key] = true
		}
	}
	if table := golden.Obj(golden.Value(c, "environ")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.environ[field.Key] = text
		}
	}
	if table := golden.Obj(golden.Value(c, "toolchain")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.toolchain[field.Key] = text
		}
	}
	if table := golden.Obj(golden.Value(c, "run")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			fake.runs[field.Key] = runSpec{rc: int(golden.Int(row, "rc")),
				stdout: golden.Str(row, "stdout"), stderr: golden.Str(row, "stderr")}
		}
	}
	if table := golden.Obj(golden.Value(c, "run_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.runRaise[field.Key] = text
		}
	}
	if table := golden.Obj(golden.Value(c, "popen")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			lines := []string{}
			for _, item := range golden.Arr(row, "lines") {
				if text, ok := item.(string); ok {
					lines = append(lines, text)
				}
			}
			fake.popen[field.Key] = popenSpec{rc: int(golden.Int(row, "rc")), lines: lines,
				pid: int(golden.Int(row, "pid")), timeout: golden.Bool(row, "timeout")}
		}
	}
	if table := golden.Obj(golden.Value(c, "popen_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.popenRaise[field.Key] = text
		}
	}
	if table := golden.Obj(golden.Value(c, "http")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			spec := httpSpec{status: int(golden.Int(row, "status")),
				errorStatus: int(golden.Int(row, "error_status"))}
			for _, item := range golden.Arr(row, "headers") {
				pair, _ := item.([]any)
				if len(pair) == 2 {
					left, _ := pair[0].(string)
					right, _ := pair[1].(string)
					spec.headers = append(spec.headers, [2]string{left, right})
				}
			}
			switch body := golden.Value(row, "body").(type) {
			case string:
				spec.body = []byte(body)
			case []any:
				spec.body = []byte(expandParts(body))
			}
			fake.httpSpec[field.Key] = spec
		}
	}
	if table := golden.Obj(golden.Value(c, "http_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.httpRaise[field.Key] = text
		}
	}
	// 项目根本身一定存在（参考实现的假件在 `injected` 里补了它）。
	root := "/proj"
	if fake.projectRaw != "" {
		profile, err := models.ParseProjectProfile([]byte(fake.projectRaw))
		if err == nil {
			root = profile.Root
		}
	}
	fake.dirs[root] = true
	return fake
}

func (f *toolsFake) addFile(path string, text string) {
	if _, seen := f.files[path]; !seen {
		f.order = append(f.order, path)
	}
	f.files[path] = text
}

func (f *toolsFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *toolsFake) callsAny() []any {
	out := make([]any, 0, len(f.calls))
	for _, item := range f.calls {
		out = append(out, item)
	}
	return out
}

func (f *toolsFake) deps() tools.Deps {
	return tools.Deps{
		FS:         f,
		ExpandUser: f.expandUser,
		Platform:   func() string { return f.platform },
		Runner:     f.stream,
		RunText:    f.runText,
		BgLauncher: f.launchBackground,
		HTTP:       f.httpDo,
		Env:        func() map[string]string { return f.environ },
		Compose: func(config map[string]any) []string {
			f.record(pyjson.F("resolve_compose", true))
			return f.compose
		},
		Toolchain: func(config map[string]any) map[string]string {
			f.record(pyjson.F("toolchain_env", config != nil))
			return f.toolchain
		},
		Now:     func() int64 { f.record(pyjson.F("time", float64(f.now))); return f.now },
		UUID:    func() string { return f.uuid },
		Events:  f,
		Pids:    f,
		GateEnv: func(string) string { return "" },
		Verify:  &toolsVerifyFake{fake: f},
		ClusterPlan: func(config map[string]any) (k8senv.Plan, error) {
			f.record(pyjson.F("cluster_plan", config != nil))
			if f.clusterRaise {
				panic(tools.PyError{Name: "RuntimeError",
					Msg: "闸门关着（金标里冻结的异常分支）"})
			}
			return planFromObject(f.clusterPlan), nil
		},
		ResolveTool: func(key string, root *string, config map[string]any) (*toolchain.Plan, error) {
			var rootValue any
			if root != nil {
				rootValue = *root
			}
			f.record(pyjson.F("resolve", pyjson.NewObjectFrom(
				pyjson.F("key", key), pyjson.F("root", rootValue))))
			if f.resolveRaise {
				panic(tools.PyError{Name: "RuntimeError",
					Msg: "工具链表读不出来（金标里冻结的异常分支）"})
			}
			spec, present := f.toolPlans[key]
			if !present {
				return nil, nil
			}
			return &toolchain.Plan{Key: key, Title: spec.title, Kind: spec.kind,
				Detail: spec.detail, Notes: spec.notes}, nil
		},
		// `kb_search` 的两条缝（`get_kb(config)` 与 `search_project_issues(...)`）：
		// 与 regen 的假件一一对应（`get_kb` 记调用、可抛**类名可控**的异常）。
		GetKB: func(config map[string]any) (tools.KBSearcher, error) {
			f.record(pyjson.F("get_kb", true))
			if f.kbRaise != "" {
				return nil, tools.PyError{Name: f.kbRaise, Msg: "no such table: kb_fts"}
			}
			return &toolsFakeKB{fake: f}, nil
		},
		ProjectIssues: func(repo string, rawError string, topK int) ([]*kb.Issue, error) {
			f.record(pyjson.F("search_project_issues", []any{repo, rawError, topK}))
			if f.kbIssuesRaise != "" {
				return nil, tools.PyError{Name: f.kbIssuesRaise, Msg: "rate limited"}
			}
			return f.issueList(), nil
		},
	}
}

// toolsFakeKB 是假知识库入口（对应 regen 的 `_FakeKB`）：只实现 `_kb_search` 用到的那一半。
type toolsFakeKB struct{ fake *toolsFake }

func (k *toolsFakeKB) Search(rawError string, topK int) (*kb.SearchResult, error) {
	k.fake.record(pyjson.F("kb_search", []any{rawError, topK}))
	if raise := golden.Obj(golden.Value(k.fake.kbSpec, "raise")); raise != nil {
		if name := golden.Str(raise, "search"); name != "" {
			return nil, tools.PyError{Name: name, Msg: golden.Str(raise, "message")}
		}
	}
	signature := golden.Obj(golden.Value(k.fake.kbSpec, "signature"))
	result := &kb.SearchResult{
		Signature: &kb.SignatureView{
			SigHash:    golden.Str(signature, "sig_hash"),
			Kind:       golden.Str(signature, "kind"),
			Normalized: golden.Str(signature, "normalized"),
		},
		Mode: "bm25",
	}
	if mode := golden.Str(k.fake.kbSpec, "mode"); mode != "" {
		result.Mode = mode
	}
	if row := golden.Obj(golden.Value(k.fake.kbSpec, "case")); row != nil {
		result.Case = kbCaseFromObject(row)
	}
	for _, raw := range golden.Arr(k.fake.kbSpec, "hits") {
		if hit := golden.Obj(raw); hit != nil {
			result.Hits = append(result.Hits, hit)
		}
	}
	return result, nil
}

func (k *toolsFakeKB) Close() {}

// kbCaseFromObject 把用例里的 `kb.case` 折回 `kb.FixCase`（`_kb_search` 只读其中四个字段）。
func kbCaseFromObject(row *pyjson.Object) *kb.FixCase {
	steps := []string{}
	for _, raw := range golden.Arr(row, "steps") {
		if text, ok := raw.(string); ok {
			steps = append(steps, text)
		}
	}
	return &kb.FixCase{
		ID: golden.Str(row, "id"), SigHash: golden.Str(row, "sig_hash"),
		Kind: golden.Str(row, "kind"), Stack: golden.Str(row, "stack"),
		DeployMethod: golden.Str(row, "deploy_method"), Symptom: golden.Str(row, "symptom"),
		RootCause: golden.Str(row, "root_cause"), Steps: steps,
		Verification: golden.Str(row, "verification"), SessionID: golden.Str(row, "session_id"),
		Status: golden.Str(row, "status"), Votes: int(golden.Int(row, "votes")),
		CreatedAt: golden.Str(row, "created_at"),
	}
}

// issueList 把用例里的 `kb_issues` 折回 `[]*kb.Issue`（**保原始类型**：number/comments
// 可能是 `json.Number` 或 null —— 它们在输出里是 `str()`，混过去就会打成另一档）。
func (f *toolsFake) issueList() []*kb.Issue {
	out := []*kb.Issue{}
	for _, row := range f.kbIssues {
		out = append(out, &kb.Issue{
			Number:   golden.Value(row, "number"),
			Title:    golden.Str(row, "title"),
			URL:      golden.Str(row, "url"),
			State:    golden.Str(row, "state"),
			Comments: golden.Value(row, "comments"),
			Text:     golden.Str(row, "text"),
		})
	}
	return out
}

// planFromObject 把用例里的 `cluster_plan` 折回 `k8senv.Plan`。
func planFromObject(obj *pyjson.Object) k8senv.Plan {
	if obj == nil {
		return k8senv.Plan{}
	}
	return k8senv.Plan{
		Kubectl:     golden.Str(obj, "kubectl"),
		Kind:        golden.Str(obj, "kind"),
		KindVersion: golden.Str(obj, "kind_version"),
		Helm:        golden.Str(obj, "helm"),
		Clusters:    golden.StrList(obj, "clusters"),
		Mirrors:     golden.StrList(obj, "mirrors"),
		NodeImage:   golden.Str(obj, "node_image"),
		KindConfig:  golden.Str(obj, "kind_config"),
		Commands:    golden.StrList(obj, "commands"),
	}
}

// ── 假 verify 引擎（P2 第二十一块：四个工具的策略分派是契约）────────────────

type toolsVerifyFake struct {
	fake *toolsFake
}

// record 记一笔"调了哪条策略、参数是什么"（**顺序也是契约**）。
func (v *toolsVerifyFake) record(name string, args []any, kwargs *pyjson.Object) {
	if kwargs == nil {
		kwargs = pyjson.NewObjectFrom()
	}
	v.fake.record(pyjson.F("verify", pyjson.NewObjectFrom(
		pyjson.F("fn", name), pyjson.F("args", args), pyjson.F("kwargs", kwargs))))
}

func (v *toolsVerifyFake) result(name string) (bool, []string) {
	if v.fake.verifyRaise[name] {
		panic(tools.PyError{Name: "RuntimeError",
			Msg: "verify 策略失败（金标里冻结的异常分支）"})
	}
	spec, present := v.fake.verifyResults[name]
	if !present {
		return true, []string{"验证通过（假件）"}
	}
	return spec.ok, spec.lines
}

// targetObject 复刻 regen 侧 `_health_target_dict`（**键集合是契约**）。
func targetObject(target models.HealthTarget) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("compose_service", optionalString(target.ComposeService)),
		pyjson.F("port", optionalInt(target.Port)),
		pyjson.F("http_path", optionalString(target.HTTPPath)),
		pyjson.F("use_healthcheck", target.UseHealthcheck),
		pyjson.F("service_unit", optionalString(target.ServiceUnit)),
		pyjson.F("k8s_app", optionalString(target.K8sApp)),
		pyjson.F("k8s_namespace", optionalString(target.K8sNamespace)),
		pyjson.F("origin", target.Origin),
	)
}

func (v *toolsVerifyFake) Compose(root string, targets []models.HealthTarget, cfg map[string]any,
	composeFile *string, ensure bool) (bool, []string, error) {
	argTargets := []any{}
	for _, target := range targets {
		argTargets = append(argTargets, targetObject(target))
	}
	v.record("verify_compose", []any{root, argTargets, toPyjson(cfg),
		optionalString(composeFile)}, pyjson.NewObjectFrom(pyjson.F("ensure", ensure)))
	ok, lines := v.result("verify_compose")
	return ok, lines, nil
}

func (v *toolsVerifyFake) Dockerfile(root string, dockerfile *string,
	ensure bool) (bool, []string, error) {
	v.record("verify_dockerfile", []any{root, optionalString(dockerfile)},
		pyjson.NewObjectFrom(pyjson.F("ensure", ensure)))
	ok, lines := v.result("verify_dockerfile")
	return ok, lines, nil
}

func (v *toolsVerifyFake) Script(targets []models.HealthTarget) (bool, []string, error) {
	argTargets := []any{}
	for _, target := range targets {
		argTargets = append(argTargets, targetObject(target))
	}
	v.record("verify_script", []any{argTargets}, nil)
	ok, lines := v.result("verify_script")
	return ok, lines, nil
}

func (v *toolsVerifyFake) ExecutedScript(targets []models.HealthTarget,
	scriptPath string, stdout string) (bool, []string, error) {
	v.record("verify_executed_script", []any{scriptPath, stdout}, nil)
	ok, lines := v.result("verify_executed_script")
	return ok, lines, nil
}

func (v *toolsVerifyFake) Local(targets []models.HealthTarget, hint string,
	bgPids []int) (bool, []string, error) {
	argTargets := []any{}
	for _, target := range targets {
		argTargets = append(argTargets, targetObject(target))
	}
	pids := []any{}
	for _, pid := range bgPids {
		pids = append(pids, pid)
	}
	v.record("verify_local", []any{argTargets, hint, pids}, nil)
	ok, lines := v.result("verify_local")
	return ok, lines, nil
}

func (v *toolsVerifyFake) Services(targets []models.HealthTarget) (bool, []string, error) {
	argTargets := []any{}
	for _, target := range targets {
		argTargets = append(argTargets, targetObject(target))
	}
	v.record("verify_services", []any{argTargets}, nil)
	ok, lines := v.result("verify_services")
	return ok, lines, nil
}

func (v *toolsVerifyFake) K8s(targets []models.HealthTarget) (bool, []string, error) {
	argTargets := []any{}
	for _, target := range targets {
		argTargets = append(argTargets, targetObject(target))
	}
	v.record("verify_k8s", []any{argTargets}, nil)
	ok, lines := v.result("verify_k8s")
	return ok, lines, nil
}

func (v *toolsVerifyFake) Helm(targets []models.HealthTarget) (bool, []string, error) {
	argTargets := []any{}
	for _, target := range targets {
		argTargets = append(argTargets, targetObject(target))
	}
	v.record("verify_helm", []any{argTargets}, nil)
	ok, lines := v.result("verify_helm")
	return ok, lines, nil
}

func (v *toolsVerifyFake) WaitK8sPods(app string, namespace string,
	timeoutS float64) (bool, []string, error) {
	v.record("wait_k8s_pods", []any{app, namespace},
		pyjson.NewObjectFrom(pyjson.F("timeout_s", timeoutS)))
	ok, lines := v.result("wait_k8s_pods")
	return ok, lines, nil
}

func (v *toolsVerifyFake) WaitPortReady(port int, timeoutS float64) (bool, []string, error) {
	v.record("wait_port_ready", []any{port},
		pyjson.NewObjectFrom(pyjson.F("timeout_s", timeoutS)))
	ok, lines := v.result("wait_port_ready")
	return ok, lines, nil
}

func (v *toolsVerifyFake) K8sEvents(namespace string) (bool, []string, error) {
	v.record("k8s_events", []any{namespace}, nil)
	ok, lines := v.result("k8s_events")
	return ok, lines, nil
}

// PortOpen 是 `env_info(refresh=true)` / `env_plan` 即时预检的假件（v0.56.108，P1-⑪）。
//
// **缺省回 false**（不是 `result()` 那个缺省 true）：`port_open` 是"此刻有人在听"
// 这种**现场事实**，假件默认说"没有"才与"用例没声明 verify_results.port_open"同义；
// 若沿用 `result()` 的 `(true, …)`，任何带健康目标的用例都会凭空多出一行
// "端口现在被占用"，把无关金标一起弄红。
func (v *toolsVerifyFake) PortOpen(port int) (bool, error) {
	v.record("port_open", []any{port}, nil)
	if v.fake.verifyRaise["port_open"] {
		panic(tools.PyError{Name: "RuntimeError",
			Msg: "verify 策略失败（金标里冻结的异常分支）"})
	}
	spec, present := v.fake.verifyResults["port_open"]
	if !present {
		return false, nil
	}
	return spec.ok, nil
}

func optionalString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func optionalInt(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

// toPyjson 把 `map[string]any` 递归折成保序对象（`jsonable` 的 Go 侧对位）。
func toPyjson(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := pyjson.NewObjectFrom()
		for key, item := range typed {
			out.Set(key, toPyjson(item))
		}
		return out
	case *pyjson.Object:
		out := pyjson.NewObjectFrom()
		for _, field := range typed.Fields() {
			out.Set(field.Key, toPyjson(field.Value))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, toPyjson(item))
		}
		return out
	default:
		return value
	}
}

func (f *toolsFake) expandUser(path string) string {
	if path == "~" {
		return f.home
	}
	if strings.HasPrefix(path, "~/") {
		return f.home + path[1:]
	}
	return path
}

// EmitLogLine 是事件总线的假件（`log_line`）。
func (f *toolsFake) EmitLogLine(line string) {
	f.record(pyjson.F("emit", []any{"log_line", line}))
}

// Record 是 `procs.record` 的假件（**绝不写 `~/.deployfix/procs.json`**）。
func (f *toolsFake) Record(pid int, root string, cwd string, argv []string, sessionID string,
	sessionDir string, port int, logPath string, label string) {
	f.record(pyjson.F("procs_record", pyjson.NewObjectFrom(
		pyjson.F("pid", pid), pyjson.F("root", root), pyjson.F("cwd", cwd),
		pyjson.F("argv", anyStrings(argv)), pyjson.F("session_id", sessionID),
		pyjson.F("session_dir", sessionDir), pyjson.F("port", port),
		pyjson.F("log_path", logPath), pyjson.F("label", label))))
}

// ── FS 假件 ─────────────────────────────────────────────────────────────────

func (f *toolsFake) Exists(path string) bool {
	f.record(pyjson.F("exists", path))
	return f.has(path) || f.dirs[path]
}

func (f *toolsFake) IsFile(path string) bool {
	f.record(pyjson.F("is_file", path))
	return f.has(path)
}

func (f *toolsFake) IsDir(path string) bool {
	f.record(pyjson.F("is_dir", path))
	return f.dirs[path]
}

func (f *toolsFake) has(path string) bool {
	if _, ok := f.binary[path]; ok {
		return true
	}
	_, ok := f.files[path]
	return ok
}

func (f *toolsFake) ReadBytes(path string) ([]byte, error) {
	f.record(pyjson.F("read_bytes", path))
	if f.bytesRaise[path] {
		return nil, fmt.Errorf("OSError: Input/output error: %s", path)
	}
	if data, ok := f.binary[path]; ok {
		return data, nil
	}
	if text, ok := f.files[path]; ok {
		return []byte(text), nil
	}
	return nil, fmt.Errorf("FileNotFoundError: %s", path)
}

func (f *toolsFake) ReadText(path string) (string, error) {
	f.record(pyjson.F("read_text", path))
	if text, ok := f.files[path]; ok {
		return text, nil
	}
	if data, ok := f.binary[path]; ok {
		return string(data), nil
	}
	return "", fmt.Errorf("FileNotFoundError: %s", path)
}

func (f *toolsFake) WriteText(path string, text string) error {
	f.record(pyjson.F("write_text", path), pyjson.F("text", text))
	f.addFile(path, text)
	return nil
}

func (f *toolsFake) MkdirAll(path string) error {
	f.record(pyjson.F("mkdir", path), pyjson.F("parents", true), pyjson.F("exist_ok", true))
	f.dirs[path] = true
	return nil
}

func (f *toolsFake) Unlink(path string) error {
	f.record(pyjson.F("unlink", path))
	delete(f.files, path)
	delete(f.binary, path)
	return nil
}

func (f *toolsFake) Rename(oldPath string, newPath string) error {
	f.record(pyjson.F("rename", []any{oldPath, newPath}))
	text, ok := f.files[oldPath]
	if !ok {
		return fmt.Errorf("FileNotFoundError: %s", oldPath)
	}
	delete(f.files, oldPath)
	f.addFile(newPath, text)
	return nil
}

// AllFiles 复刻 `Path(root).rglob(pattern)`：**枚举顺序 = 声明序**（假件的约定，
// 不是契约 —— 参考实现也没排序，见 §12.19）。
func (f *toolsFake) AllFiles(root string, pattern string) []string {
	f.record(pyjson.F("rglob", pattern), pyjson.F("root", root))
	out := []string{}
	prefix := strings.TrimRight(root, "/") + "/"
	for _, path := range f.order {
		if !strings.HasPrefix(path, prefix) {
			continue
		}
		matched, err := filepath.Match(pattern, filepath.Base(path))
		if err == nil && matched {
			out = append(out, path)
		}
	}
	return out
}

// ReadDir 复刻 `Path(path).iterdir()`：只列**一层**直接子项（v0.56.108 加，
// 现有金标没有用例走它 —— 列目录的行为由 `listdir_internal_test.go` 覆盖）。
func (f *toolsFake) ReadDir(path string) ([]tools.DirEntry, error) {
	f.record(pyjson.F("read_dir", path))
	if !f.dirs[path] {
		return nil, fmt.Errorf("NotADirectoryError: %s", path)
	}
	prefix := strings.TrimRight(path, "/") + "/"
	seen := map[string]tools.DirEntry{}
	add := func(candidate string) {
		if !strings.HasPrefix(candidate, prefix) {
			return
		}
		rest := candidate[len(prefix):]
		if rest == "" {
			return
		}
		name := rest
		isDir := false
		if index := strings.Index(rest, "/"); index >= 0 {
			name = rest[:index]
			isDir = true
		}
		seen[name] = tools.DirEntry{Name: name, IsDir: isDir || f.dirs[candidate]}
	}
	for _, candidate := range f.order {
		add(candidate)
	}
	for candidate := range f.dirs {
		add(candidate)
	}
	out := make([]tools.DirEntry, 0, len(seen))
	for _, entry := range seen {
		out = append(out, entry)
	}
	return out, nil
}

// ── 子进程假件 ──────────────────────────────────────────────────────────────

func (f *toolsFake) runText(argv []string, cwd string, timeoutSeconds int) (*tools.RunResult, error) {
	key := strings.Join(argv, " ")
	f.record(pyjson.F("run_text", anyStrings(argv)),
		pyjson.F("cwd", nullableString(cwd)), pyjson.F("timeout", timeoutSeconds))
	switch f.runRaise[key] {
	case "timeout":
		return nil, tools.ErrRunTimeout
	case "filenotfound":
		return nil, tools.ExecutableNotFoundError{Path: argv[0]}
	case "oserror":
		return nil, fmt.Errorf("OSError: runner 起不来")
	}
	spec, ok := f.runs[key]
	if !ok {
		spec = runSpec{rc: 0}
	}
	return &tools.RunResult{Code: spec.rc, Output: spec.stdout + spec.stderr, Stderr: spec.stderr}, nil
}

func (f *toolsFake) stream(argv []string, cwd string, env map[string]string,
	timeoutSeconds int, onLine func(string)) (*tools.RunResult, error) {
	key := strings.Join(argv, " ")
	f.recordStreamPopen(argv, cwd, env, -3, -1, -2, 0)
	switch f.popenRaise[key] {
	case "filenotfound":
		return nil, tools.ExecutableNotFoundError{Path: argv[0]}
	case "oserror":
		return nil, fmt.Errorf("OSError: [WinError 2] 系统找不到指定的文件。")
	}
	spec, ok := f.popen[key]
	if !ok {
		spec = popenSpec{pid: 4242}
	}
	if spec.timeout {
		f.record(pyjson.F("popen_timeout", timeoutSeconds))
		f.record(pyjson.F("kill", argv[0]))
		return nil, tools.ErrRunTimeout
	}
	output := ""
	for _, line := range spec.lines {
		if onLine != nil {
			onLine(strings.TrimSuffix(line, "\n"))
		}
		output += line
	}
	return &tools.RunResult{Code: spec.rc, Output: output}, nil
}

func (f *toolsFake) launchBackground(argv []string, cwd string, env map[string]string,
	logPath string) (int, error) {
	f.record(pyjson.F("open", logPath), pyjson.F("mode", "w"))
	f.addFile(logPath, "")
	key := strings.Join(argv, " ")
	f.recordStreamPopen(argv, cwd, env, nil, "<fh>", -2, nil)
	if kind := f.popenRaise[key]; kind != "" {
		return 0, fmt.Errorf("OSError: 后台启动失败")
	}
	spec := f.popen[key]
	if spec.pid == 0 {
		spec.pid = 4242
	}
	return spec.pid, nil
}

func (f *toolsFake) recordStreamPopen(argv []string, cwd string, env map[string]string,
	stdin any, stdout any, stderr any, bufsize any) {
	base := map[string]string{}
	for key, value := range f.environ {
		base[key] = value
	}
	for key, value := range f.toolchain {
		base[key] = value
	}
	added := pyjson.NewObjectFrom()
	for key, value := range env {
		if base[key] != value {
			added.Set(key, value)
		}
	}
	f.record(pyjson.F("popen", anyStrings(argv)), pyjson.F("cwd", cwd),
		pyjson.F("env_added", added), pyjson.F("stdin", stdin),
		pyjson.F("stdout", stdout), pyjson.F("stderr", stderr),
		pyjson.F("bufsize", bufsize))
}

// ── HTTP 假件 ───────────────────────────────────────────────────────────────

func (f *toolsFake) httpDo(req tools.HTTPRequest) (*tools.HTTPResponse, error) {
	ignoreProxy := true
	noRedirect := !req.FollowRedirect
	f.record(pyjson.F("http_opener", pyjson.NewObjectFrom(
		pyjson.F("ignore_proxy", ignoreProxy), pyjson.F("no_redirect", noRedirect))))
	headers := pyjson.NewObjectFrom()
	for _, header := range req.Headers {
		headers.Set(header[0], header[1])
	}
	f.record(pyjson.F("http_open", []any{req.URL, headers, req.TimeoutSeconds}))
	if kind := f.httpRaise[req.URL]; kind == "connrefused" {
		return nil, &tools.PyNetError{Name: "ConnectionRefusedError",
			Msg: "[Errno 111] Connection refused"}
	}
	spec, ok := f.httpSpec[req.URL]
	if !ok {
		spec = httpSpec{status: 200}
	}
	body := spec.body
	outHeaders := [][2]string{}
	for _, header := range spec.headers {
		outHeaders = append(outHeaders, header)
	}
	if spec.errorStatus != 0 {
		// 参考实现抓的是 `HTTPError`，在**它的** `read()` 里读 body：
		// 那条路**不进**假件的 `resp.read`，所以没有 `http_read` 记一笔。
		if req.ReadLimit > 0 && len(body) > req.ReadLimit+1 {
			body = body[:req.ReadLimit+1]
		}
		return nil, &tools.HTTPStatusError{Status: spec.errorStatus, Headers: outHeaders, Body: body}
	}
	if req.ReadLimit > 0 {
		f.record(pyjson.F("http_read", req.ReadLimit+1))
		if len(body) > req.ReadLimit+1 {
			body = body[:req.ReadLimit+1]
		}
	} else {
		body = []byte{}
	}
	return &tools.HTTPResponse{Status: spec.status, Headers: outHeaders, Body: body}, nil
}

// ── 上下文假件 ──────────────────────────────────────────────────────────────

func (f *toolsFake) context(c *pyjson.Object) *tools.ToolContext {
	projectJSON := f.projectRaw
	if projectJSON == "" {
		projectJSON = `{"root": "/proj"}`
	}
	profile, err := models.ParseProjectProfile([]byte(projectJSON))
	if err != nil {
		panic("tools 金标：project 解析失败 " + err.Error())
	}
	env := models.NewEnvFingerprint()
	if f.envRaw != "" {
		parsed, envErr := models.ParseEnvFingerprint([]byte(f.envRaw))
		if envErr == nil {
			env = parsed
		}
	}
	sessionDir := golden.Str(c, "session_dir")
	if sessionDir == "" {
		sessionDir = "/sess/s1"
	}
	ctx := tools.NewToolContext(profile, env, sessionDir)
	// The golden runner records commands rather than executing them on the host.
	ctx.AllowHostSandboxFallback(true)
	ctx.Events = f
	if table := golden.Obj(golden.Value(c, "config")); table != nil {
		ctx.Config = objectToMap(table)
	}
	if golden.Bool(c, "snapshot") {
		ctx.Snapshot = &fakeSnapshot{fake: f, entries: []any{}}
	}
	if golden.Bool(c, "io") {
		ctx.IO = tools.NewRunIO(sessionDir, int(golden.Int(c, "index")))
	}
	if golden.Has(c, "tool_output_chars") {
		ctx.ToolOutputChars = int(golden.Int(c, "tool_output_chars"))
	}
	if golden.Has(c, "log_tail_lines") {
		ctx.LogTailLines = int(golden.Int(c, "log_tail_lines"))
	}
	ctx.Store = &fakeStore{fake: f}
	ctx.SessionID = "s-test"
	if golden.Has(c, "session") {
		ctx.SessionID = golden.Str(c, "session")
	}
	ctx.RequestApproval = func(request tools.ApprovalRequest) bool {
		f.record(pyjson.F("approval", pyjson.NewObjectFrom(
			pyjson.F("kind", request.Kind), pyjson.F("tier", request.Tier),
			pyjson.F("danger", request.Danger), pyjson.F("description", request.Description),
			pyjson.F("command", request.Command), pyjson.F("diff", request.Diff))))
		return f.answer
	}
	if golden.Bool(c, "cancel") {
		ctx.CancelEvent = func() bool { return true }
	}
	ctx.BgPids = append([]int{}, f.bgPids...)
	return ctx
}

func (f *toolsFake) resultObject(result tools.ToolResult) *pyjson.Object {
	var data any = result.Data
	if result.Data == nil {
		data = pyjson.NewObjectFrom()
	}
	return pyjson.NewObjectFrom(
		pyjson.F("ok", result.OK),
		pyjson.F("output", result.Output),
		pyjson.F("data", data),
		pyjson.F("approval_used", result.ApprovalUsed),
	)
}

type fakeSnapshot struct {
	fake    *toolsFake
	entries []any
}

func (s *fakeSnapshot) Entries() []any {
	s.fake.record(pyjson.F("snapshot_entries", true))
	return append([]any{}, s.entries...)
}

func (s *fakeSnapshot) RecordExecPre(argv []string) any {
	s.fake.record(pyjson.F("record_exec_pre", anyStrings(argv)))
	entry := pyjson.NewObjectFrom(pyjson.F("argv", anyStrings(argv)))
	s.entries = append(s.entries, entry)
	return entry
}

func (s *fakeSnapshot) BackupFile(path string) (any, error) {
	s.fake.record(pyjson.F("backup_file", path))
	return pyjson.NewObjectFrom(pyjson.F("path", path)), nil
}

type fakeStore struct{ fake *toolsFake }

func (s *fakeStore) AddCommand(sessionID string, argv []string, tier int, approval string,
	exitCode *int) {
	var code any
	if exitCode != nil {
		code = *exitCode
	}
	s.fake.record(pyjson.F("audit_command", []any{sessionID, anyStrings(argv), tier, approval, code}))
}

func (s *fakeStore) AddPatch(sessionID string, path string, approved bool, diff string) {
	s.fake.record(pyjson.F("audit_patch", []any{sessionID, path, approved}))
}

// ── 杂项 ────────────────────────────────────────────────────────────────────

func argsOf(c *pyjson.Object) *pyjson.Object {
	args := golden.Obj(golden.Value(c, "args"))
	if args == nil {
		return pyjson.NewObjectFrom()
	}
	return args
}

// partsText 展开 `[[字符, 次数], …]`（用例里长文本的紧凑写法）。
func partsText(c *pyjson.Object, key string) string {
	value := golden.Value(c, key)
	if items, ok := value.([]any); ok {
		return expandParts(items)
	}
	text, _ := value.(string)
	return text
}

func expandParts(items []any) string {
	builder := strings.Builder{}
	for _, raw := range items {
		pair, ok := raw.([]any)
		if !ok || len(pair) != 2 {
			continue
		}
		text, _ := pair[0].(string)
		count := int(golden.Int(pyjson.NewObjectFrom(pyjson.F("n", pair[1])), "n"))
		for index := 0; index < count; index++ {
			builder.WriteString(text)
		}
	}
	return builder.String()
}

func objectKeys(args *pyjson.Object) []string {
	keys := []string{}
	if args == nil {
		return keys
	}
	for _, field := range args.Fields() {
		keys = append(keys, field.Key)
	}
	sort.Strings(keys)
	return keys
}

func objectToMap(obj *pyjson.Object) map[string]any {
	out := map[string]any{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

func fieldKeys(obj *pyjson.Object) []string {
	keys := []string{}
	if obj == nil {
		return keys
	}
	for _, field := range obj.Fields() {
		keys = append(keys, field.Key)
	}
	return keys
}

func anyStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func nullableString(text string) any {
	if text == "" {
		return nil
	}
	return text
}

func normalizeURL(url string) string {
	url = strings.TrimSpace(url)
	if url == "" || strings.Contains(url, "://") {
		return url
	}
	return "http://" + url
}

func mustHex(t *testing.T, text string) []byte {
	t.Helper()
	out := []byte{}
	for index := 0; index+1 < len(text); index += 2 {
		value, err := strconv.ParseUint(text[index:index+2], 16, 8)
		if err != nil {
			t.Fatalf("非法 hex：%s", text)
		}
		out = append(out, byte(value))
	}
	return out
}

func pyjsonMust(t *testing.T, obj *pyjson.Object) string {
	t.Helper()
	data, err := json.Marshal(pyjsonToGo(obj))
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	return string(data)
}

// serializeAny 把任意保序值折成 JSON 文本（只为"这条用例里有没有 <HOME>"这类判据）。
func serializeAny(t *testing.T, value any) string {
	t.Helper()
	buffer := &bytes.Buffer{}
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(pyjsonToGo(value)); err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	return buffer.String()
}

// pyjsonToGo 把保序对象/数组折成 `encoding/json` 认的形状（`models.Parse*` 要 JSON 字节）。
func pyjsonToGo(value any) any {
	switch typed := value.(type) {
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range typed.Fields() {
			out[field.Key] = pyjsonToGo(field.Value)
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, pyjsonToGo(item))
		}
		return out
	default:
		return value
	}
}

func toolsIsError(value any) bool {
	object := golden.Obj(value)
	if object == nil {
		return false
	}
	inner := golden.Obj(golden.Value(object, "result"))
	if inner == nil {
		return false
	}
	_, ok := inner.Get("error")
	return ok
}

func toolsShorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// toolsDiffRegion 只打印**第一处差异的上下文**（900 字符的两份全文对不上时没法看）。
func toolsDiffRegion(want string, got string) string {
	wantRunes, gotRunes := []rune(want), []rune(got)
	index := 0
	for index < len(wantRunes) && index < len(gotRunes) && wantRunes[index] == gotRunes[index] {
		index++
	}
	window := 200
	from := index - 40
	if from < 0 {
		from = 0
	}
	to := index + window
	return "  第一处差异在第 " + strconv.Itoa(index) + " 个字符：\n" +
		"  参考: …" + toolsShorten(string(runeSlice(wantRunes, from, to)), window+40) + "\n" +
		"  Go  : …" + toolsShorten(string(runeSlice(gotRunes, from, to)), window+40)
}

func runeSlice(items []rune, from int, to int) []rune {
	if from > len(items) {
		from = len(items)
	}
	if to > len(items) {
		to = len(items)
	}
	return items[from:to]
}

var _ = json.Marshal
