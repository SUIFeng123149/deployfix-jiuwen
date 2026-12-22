package intake_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

// P3 第十块：三个补盲模块的金标重放（`intent` / `deploy_options` / `env_requirements`）。
//
// 三个域的注入面各只有一到三处（全部是"读这台机器"的输入），重放时一律喂假件：
//
//	intent       假 `gateway_for_config` + 假 `gateway.chat`（**不出网、不调模型**）
//	deployopts   假 `Path`（只读文件系统）+ 假 `socket`（bind 试探）+ 假 `Path.mkdir`
//	envreq       假 `Path`（只读文件系统）
//
// **一次真读盘/真写盘/真 bind/真出网/真子进程都没有。**
//
// 两条与本轮特有的口径有关的事：
//
//  1. `calls` 逐条比对（"读了哪些机器"的清单）—— `detect_port` 那条证据链
//     （meta → compose 四个名字 → Dockerfile 两个名字）与 `extract_requirements` 的
//     需求源顺序都靠它钉住；
//  2. **异常正文掩码**：`degrade_reason`（intent）与 `ensure_dir` 的失败文案
//     （deployopts）里嵌着 CPython 的异常类名 + 正文，Go 侧不可能逐字节复现 ⇒
//     实现侧按 `MaskDegradeReason` / 同一个正则折成 `<EXC>`（两边一起掩）；
//     envreq 唯一那条错误分支按仓库口径**只冻类名**（`{"error": "<EXC>"}`），
//     正文由 `TestEnvReqPackageJSONErrorNamesTheCase` 单独钉。
func TestGoldenIntent(t *testing.T) {
	runGoldenP310(t, "intent", 58, runIntentCase)
}

// TestGoldenDeployOpts 是 `intake/deploy_options.py`（整模块）的重放。
func TestGoldenDeployOpts(t *testing.T) {
	runGoldenP310(t, "deployopts", 132, runDeployOptsCase)
}

// TestGoldenEnvReq 是 `intake/env_requirements.py` 的重放。
func TestGoldenEnvReq(t *testing.T) {
	runGoldenP310(t, "envreq", 67, runEnvReqCase)
}

// runGoldenP310 是三个域共用的重放骨架：逐条比 `result` 与 `calls`（规范化后逐字节）。
func runGoldenP310(t *testing.T, domain string, wantCases int,
	run func(*testing.T, *pyjson.Object) *pyjson.Object) {
	t.Helper()
	cases, expected, err := golden.Load(domain)
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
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
		got := run(t, c)
		compareGoldenP310(t, domain, id, want, got)
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

// compareGoldenP310 比两份信封（`{result, calls}`）：先比 `result`，再比 `calls`。
func compareGoldenP310(t *testing.T, domain, id string, want, got *pyjson.Object) {
	t.Helper()
	wantResult := golden.Value(want, "result")
	gotResult := golden.Value(got, "result")
	if domain == "envreq" {
		// envreq 只有一条错误分支（`package.json` 顶层不是对象）—— 参考实现抛的是
		// **未捕获的 AttributeError**，按仓库口径只冻类名（见文件头）。
		wantResult = dropExcMessage(wantResult)
		gotResult = dropExcMessage(gotResult)
	}
	if wantCanon, gotCanon := pyjson.CanonicalString(wantResult), pyjson.CanonicalString(gotResult); wantCanon != gotCanon {
		t.Errorf("%s/%s result 不一致\n  参考: %s\n  Go  : %s", domain, id,
			truncate(wantCanon, 700), truncate(gotCanon, 700))
	}
	wantCalls := pyjson.CanonicalString(golden.Value(want, "calls"))
	gotCalls := pyjson.CanonicalString(golden.Value(got, "calls"))
	if wantCalls != gotCalls {
		t.Errorf("%s/%s calls 不一致（读了哪些机器）\n  参考: %s\n  Go  : %s", domain, id,
			truncate(wantCalls, 700), truncate(gotCalls, 700))
	}
}

// dropExcMessage 把 `{"error": "<EXC>", "message": "…CPython 正文…"}` 折成只留类名。
func dropExcMessage(value any) any {
	obj := golden.Obj(value)
	if obj == nil {
		return value
	}
	if golden.Str(obj, "error") != "<EXC>" {
		return value
	}
	if _, present := obj.Get("message"); !present {
		return value
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		if field.Key == "message" {
			continue
		}
		out.Set(field.Key, field.Value)
	}
	return out
}

// ── ① intent ────────────────────────────────────────────────────────────────

// fakeGatewayP310 是 `LLMGateway.chat` 的替身（记录 messages + temperature）。
type fakeGatewayP310 struct {
	calls   *[]any
	content any
	raise   string
}

func (g fakeGatewayP310) Chat(messages []intake.ChatMessage, temperature float64) (string, error) {
	items := make([]any, 0, len(messages))
	for _, message := range messages {
		items = append(items, pyjson.NewObjectFrom(
			pyjson.F("role", message.Role), pyjson.F("content", message.Content)))
	}
	*g.calls = append(*g.calls, pyjson.NewObjectFrom(
		pyjson.F("chat", pyjson.NewObjectFrom(
			pyjson.F("messages", items), pyjson.F("temperature", temperature)))))
	if g.raise != "" {
		return "", errors.New(g.raise)
	}
	if text, ok := g.content.(string); ok {
		return text, nil
	}
	return "", nil
}

// intentKeyTables 三张关键词表（`hit` 那一组用例按名字点名）。
var intentKeyTables = map[string][]string{
	"debug":     intake.DebugKeys,
	"preflight": intake.PreflightKeys,
	"deploy":    intake.DeployKeys,
}

// intentDecisionP310 把判定折成金标里的七个字段（**键序即契约**）。
func intentDecisionP310(decision intake.IntentDecision) *pyjson.Object {
	var location any
	if decision.Location != nil {
		location = *decision.Location
	}
	return pyjson.NewObjectFrom(
		pyjson.F("intent", decision.Intent),
		pyjson.F("location", location),
		pyjson.F("note", decision.Note),
		pyjson.F("confidence", decision.Confidence),
		pyjson.F("degraded", decision.Degraded()),
		pyjson.F("label", decision.Label()),
		pyjson.F("degrade_reason", intake.MaskDegradeReason(decision.DegradeReason)),
	)
}

func stringOrNilP310(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func runIntentCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fn := golden.Str(c, "fn")
	text := golden.Str(c, "text")
	calls := []any{}
	spec := golden.Obj(golden.Value(c, "llm"))
	gateway := fakeGatewayP310{calls: &calls}
	if spec != nil {
		gateway.content = golden.Value(spec, "content")
		gateway.raise = golden.Str(spec, "chat_raise")
	}
	config := mapOfP310(golden.Obj(golden.Value(c, "config")))
	buildRaise := ""
	if spec != nil {
		buildRaise = golden.Str(spec, "build_raise")
	}
	// `ClassifyGateway` 的替身：把 `retries_per_provider=1` 记进 calls ——
	// 那是**生产构造器**的写死参数（参考实现的 `gateway_for_config(config,
	// retries_per_provider=1)`），Go 侧由 `systemClassifyGateway` 持有。
	builder := func(cfg map[string]any) (intake.Gateway, error) {
		// `nil` map 与"空 dict"在规范化文本里必须分得开（参考实现传 None 时是 `null`）——
		// `any(nilMap)` 会被折成 `{}`，所以这里显式降回 nil。
		var recorded any
		if cfg != nil {
			recorded = cfg
		}
		calls = append(calls, pyjson.NewObjectFrom(pyjson.F("build", pyjson.NewObjectFrom(
			pyjson.F("config", recorded), pyjson.F("retries_per_provider", 1)))))
		if buildRaise != "" {
			return nil, errors.New(buildRaise)
		}
		return gateway, nil
	}
	deps := intake.Deps{ClassifyGateway: builder}

	var result any
	switch fn {
	case "classify":
		options := intake.ClassifyOptions{Config: config}
		if golden.Str(c, "inject") == "direct" {
			options.Gateway = gateway
		}
		result = intentDecisionP310(deps.ClassifyIntent(text, options))
	case "rule_fallback":
		result = intentDecisionP310(intake.RuleFallback(text, golden.Str(c, "reason")))
	case "extract_location":
		result = stringOrNilP310(intake.ExtractLocation(text))
	case "clean_location":
		result = stringOrNilP310(intake.CleanLocation(golden.Value(c, "value")))
	case "normalize_llm_location":
		result = stringOrNilP310(intake.NormalizeLLMLocation(golden.Value(c, "value")))
	case "hit":
		table, known := intentKeyTables[golden.Str(c, "table")]
		if !known {
			t.Fatalf("未知关键词表：%s", golden.Str(c, "table"))
		}
		result = intake.HitKeys(strings.ToLower(text), table)
	default:
		t.Fatalf("未知 fn：%s", fn)
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", calls))
}

// ── ② deploy_options ────────────────────────────────────────────────────────

// treeP310 是用例声明的那棵只读假树（`fs.dirs` / `fs.files`）。
type treeP310 struct {
	kind      map[string]string
	order     []string
	text      map[string]string
	readFail  map[string]bool
	calls     *[]any
	home      string
	ports     map[int]bool
	mkdirFail bool
}

func newTreeP310(c *pyjson.Object) *treeP310 {
	tree := &treeP310{kind: map[string]string{}, text: map[string]string{},
		readFail: map[string]bool{}, calls: &[]any{}, home: "/home/tester", ports: map[int]bool{}}
	tree.home = orDefaultP310(golden.Str(c, "home"), "/home/tester")
	if spec := golden.Obj(golden.Value(c, "fs")); spec != nil {
		for _, item := range golden.Arr(spec, "dirs") {
			tree.put(pyTextP310(item), "dir", "")
		}
		files := golden.Obj(golden.Value(spec, "files"))
		if files != nil {
			for _, field := range files.Fields() {
				meta := golden.Obj(field.Value)
				text := ""
				fail := false
				if meta != nil {
					text = golden.Str(meta, "text")
					fail = golden.Bool(meta, "read_fail")
				}
				tree.put(field.Key, "file", text)
				tree.readFail[field.Key] = fail
			}
		}
	}
	for _, item := range golden.Arr(c, "ports_in_use") {
		tree.ports[intOfP310(item)] = true
	}
	tree.mkdirFail = golden.Bool(c, "mkdir_fail")
	return tree
}

func (t *treeP310) put(p, kind, text string) {
	p = strings.TrimRight(p, "/")
	if p == "" {
		p = "/"
	}
	if _, present := t.kind[p]; !present {
		t.order = append(t.order, p)
	}
	t.kind[p] = kind
	if kind == "file" {
		t.text[p] = text
	}
}

func (t *treeP310) add(key string, value any) {
	*t.calls = append(*t.calls, pyjson.NewObjectFrom(pyjson.F(key, value)))
}

func (t *treeP310) children(base string) []string {
	prefix := strings.TrimRight(base, "/") + "/"
	out := []string{}
	for _, item := range t.order {
		if strings.HasPrefix(item, prefix) && !strings.Contains(item[len(prefix):], "/") {
			out = append(out, item)
		}
	}
	return out
}

func (t *treeP310) readText(p string) (string, error) {
	t.add("read", p)
	if t.readFail[p] {
		return "", errors.New("input/output error")
	}
	text, present := t.text[p]
	if !present {
		return "", fmt.Errorf("no such file or directory: %s", p)
	}
	return text, nil
}

func (t *treeP310) expandUser(p string) string {
	t.add("expanduser", p)
	if p == "~" {
		return t.home
	}
	if strings.HasPrefix(p, "~/") {
		return t.home + p[1:]
	}
	return p
}

// statP310 复刻 `path.exists() and not path.is_dir()` 的**短路记账**（与 webapi 域同口径）。
func (t *treeP310) stat(p string) (bool, bool) {
	t.add("exists", p)
	kind, present := t.kind[p]
	if !present {
		return false, false
	}
	t.add("is_dir", p)
	return true, kind == "dir"
}

// fsP310 是 `Deps.FS` 的替身（只有 `MkdirAll` / `ReadText` 会被这一层用到）。
type fsP310 struct{ tree *treeP310 }

func (f fsP310) Exists(p string) bool { f.tree.add("unexpected_exists", p); return false }
func (f fsP310) IsDir(p string) bool  { f.tree.add("unexpected_is_dir", p); return false }
func (f fsP310) ListDir(p string) ([]string, error) {
	f.tree.add("unexpected_listdir", p)
	return nil, nil
}
func (f fsP310) MkdirAll(p string) error {
	f.tree.add("mkdir", p)
	if f.tree.mkdirFail {
		return errors.New("permission denied")
	}
	f.tree.put(p, "dir", "")
	return nil
}
func (f fsP310) WriteText(p, content string) error { f.tree.add("unexpected_write", p); return nil }
func (f fsP310) ReadText(p string) (string, error) { return f.tree.readText(p) }
func (f fsP310) RemoveAll(p string) error          { f.tree.add("unexpected_remove", p); return nil }

// detectFSP310 是 `Deps.DetectFS` 的替身（只有 `IsDir` / `IsFile` / `ReadText` / `Glob` 会被用到）。
type detectFSP310 struct{ tree *treeP310 }

func (f detectFSP310) Exists(p string) bool { f.tree.add("unexpected_exists", p); return false }
func (f detectFSP310) IsFile(p string) bool {
	f.tree.add("is_file", p)
	return f.tree.kind[p] == "file"
}
func (f detectFSP310) IsDir(p string) bool {
	f.tree.add("is_dir", p)
	return f.tree.kind[p] == "dir"
}
func (f detectFSP310) ListDir(p string) []string { f.tree.add("unexpected_listdir", p); return nil }
func (f detectFSP310) Glob(base, pattern string) []string {
	f.tree.add("glob", []any{base, pattern})
	out := []string{}
	for _, item := range f.tree.children(base) {
		name := item[strings.LastIndex(item, "/")+1:]
		if matched, err := path.Match(pattern, name); err == nil && matched {
			out = append(out, item)
		}
	}
	return out
}
func (f detectFSP310) RGlob(base, pattern string) []string {
	f.tree.add("unexpected_rglob", base)
	return nil
}
func (f detectFSP310) ReadText(p string) (string, error) { return f.tree.readText(p) }
func (f detectFSP310) OpenText(p string) (string, error) { return f.tree.readText(p) }
func (f detectFSP310) Resolve(p string) string {
	f.tree.add("unexpected_resolve", p)
	return p
}

// optsErrorP310 把 `OptionsError` 折成金标里的错误形状；`mask` 时掩掉异常细节。
func optsErrorP310(err error, mask bool) *pyjson.Object {
	if err == nil {
		return pyjson.NewObjectFrom(pyjson.F("error", nil), pyjson.F("message", nil))
	}
	message := err.Error()
	if mask {
		message = maskExcParenTailP310(message)
	}
	return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"), pyjson.F("message", message))
} // maskExcParenTailP310 把文案末尾 `（…）` 里的异常细节掩成 `（<EXC>）`
// （与 `testdata/golden/deployopts/regen.py` 的 `_mask_exc` 同形）。
func maskExcParenTailP310(text string) string {
	open := strings.LastIndex(text, "（")
	if open < 0 || !strings.HasSuffix(text, "）") {
		return text
	}
	return text[:open] + "（<EXC>）"
}

func templateFromCaseP310(c *pyjson.Object, key string) *intake.Template {
	params := []intake.Param{}
	for _, item := range golden.Arr(c, key) {
		entry := golden.Obj(item)
		params = append(params, intake.Param{
			Key: golden.Str(entry, "key"), Default: pyTextOrEmptyP310(golden.Value(entry, "default"))})
	}
	return intake.NewTemplate("probe", "探针", nil, params, "", "")
}

func runDeployOptsCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fn := golden.Str(c, "fn")
	tree := newTreeP310(c)
	deps := intake.Deps{
		FS:         fsP310{tree: tree},
		DetectFS:   detectFSP310{tree: tree},
		ExpandUser: tree.expandUser,
		PortProbe: func(port int) bool {
			tree.add("bind", []any{"", port})
			tree.add("close", true)
			return tree.ports[port]
		},
	}
	payload := func(result any, err error) *pyjson.Object {
		if err == nil {
			return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("error", nil))
		}
		message := err.Error()
		if fn == "ensure_dir" {
			// `ensure_dir` 的失败文案里嵌着 CPython 的异常类名 + 正文 ⇒ 两边一起掩
			// （见 `testdata/golden/deployopts/regen.py` 的 `_mask_exc`）。
			message = maskExcParenTailP310(message)
		}
		return pyjson.NewObjectFrom(pyjson.F("result", nil), pyjson.F("error", "<EXC>"),
			pyjson.F("message", message))
	}
	options := func() *pyjson.Object { return golden.Obj(golden.Value(c, "opts")) }

	var result *pyjson.Object
	switch fn {
	case "parse_port":
		port, err := intake.ParsePort(golden.Value(c, "value"))
		result = payload(intOrNilP310(port), err)
	case "normalize_dir":
		dir, err := intake.NormalizeDir(golden.Value(c, "value"), golden.Str(c, "base_dir"),
			tree.expandUser, tree.stat)
		result = payload(dirOrNilP310(dir), err)
	case "normalize":
		raw := golden.Obj(golden.Value(c, "raw"))
		opts, err := intake.NormalizeOptions(raw, golden.Str(c, "base_dir"), tree.expandUser, tree.stat)
		result = payload(opts, err)
	case "ensure_dir":
		dir, err := deps.EnsureDir(golden.Str(c, "path"))
		result = payload(dirOrNilP310(dir), err)
	case "compose_host_port":
		result = payload(intOrNilP310(intake.ComposeHostPort(golden.Str(c, "text"))), nil)
	case "meta_port":
		result = payload(intOrNilP310(deps.MetaPort(golden.Str(c, "root"))), nil)
	case "detect_port":
		var root *string
		if value := golden.Value(c, "root"); value != nil {
			text := pyTextP310(value)
			root = &text
		}
		result = payload(intOrNilP310(deps.DetectPort(root)), nil)
	case "port_conflict":
		var port *int
		if value := golden.Value(c, "port"); value != nil {
			number := intOfP310(value)
			port = &number
		}
		used := []int{}
		for _, item := range golden.Arr(c, "ports_in_use") {
			used = append(used, intOfP310(item))
		}
		result = payload(intake.PortConflict(port, used), nil)
	case "probe_port_in_use":
		var port *int
		if value := golden.Value(c, "port"); value != nil {
			number := intOfP310(value)
			port = &number
		}
		result = payload(deps.ProbePortInUse(port), nil)
	case "location_kind":
		result = payload(intake.LocationKind(pyTextOrEmptyP310(golden.Value(c, "location"))), nil)
	case "is_url_source":
		result = payload(intake.IsURLSource(optionalStringP310(golden.Value(c, "location"))), nil)
	case "is_remote":
		result = payload(intake.IsRemote(optionalStringP310(golden.Value(c, "location"))), nil)
	case "suggest":
		result = payload(deps.Suggest(optionalStringP310(golden.Value(c, "location")),
			golden.Str(c, "scaffold_dir"), optionalIntP310(golden.Value(c, "scaffold_port"))), nil)
	case "primary_port_param":
		result = payload(intake.PrimaryPortParam(templateFromCaseP310(c, "params")), nil)
	case "template_default_port":
		result = payload(intOrNilP310(intake.TemplateDefaultPort(templateFromCaseP310(c, "params"))), nil)
	case "apply_scaffold_port":
		result = payload(intake.ApplyScaffoldPort(options(), paramsFromCaseP310(c),
			templateFromCaseP310(c, "params_spec")).Object(), nil)
	case "is_empty":
		result = payload(intake.IsEmpty(options()), nil)
	case "summary":
		result = payload(intake.Summary(options()), nil)
	case "requirements_block":
		result = payload(intake.RequirementsBlock(options()), nil)
	default:
		t.Fatalf("未知 fn：%s", fn)
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", *tree.calls))
}

// paramsFromCaseP310 把用例声明的 `params` 折成保序参数表（nil → nil）。
func paramsFromCaseP310(c *pyjson.Object) *intake.Params {
	raw := golden.Obj(golden.Value(c, "params"))
	if raw == nil {
		return nil
	}
	out := intake.NewParams()
	for _, field := range raw.Fields() {
		out.Set(field.Key, pyTextP310(field.Value))
	}
	return out
}

func intOrNilP310(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

func dirOrNilP310(value string) any { return value }

func optionalStringP310(value any) *string {
	if value == nil {
		return nil
	}
	text := pyTextP310(value)
	return &text
}

func optionalIntP310(value any) *int {
	if value == nil {
		return nil
	}
	number := intOfP310(value)
	return &number
}

// intOfP310 把金标里解出来的数字折成 int（`json.Number` / int / int64 / float64 都认）。
func intOfP310(value any) int {
	switch item := value.(type) {
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number)
		}
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	}
	return 0
}

func pyTextOrEmptyP310(value any) string {
	if value == nil {
		return ""
	}
	return pyTextP310(value)
}

// pyTextP310 复刻 `str(value)` 的"够用档"（用例里只出现字符串 / 整数 / null）。
func pyTextP310(value any) string {
	switch item := value.(type) {
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case nil:
		return ""
	}
	return fmt.Sprintf("%v", value)
}

func orDefaultP310(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// ── ③ env_requirements ──────────────────────────────────────────────────────

func runEnvReqCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fn := golden.Str(c, "fn")
	tree := newTreeP310(c)
	deps := intake.Deps{DetectFS: detectFSP310{tree: tree}}
	root := golden.Str(c, "root")
	if root == "" {
		root = "/proj"
	}
	payload := func(result any, err error) *pyjson.Object {
		if err != nil {
			return pyjson.NewObjectFrom(pyjson.F("result", nil), pyjson.F("error", "<EXC>"),
				pyjson.F("message", err.Error()))
		}
		return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("error", nil))
	}
	requirements := func(items []intake.Requirement) []any {
		out := make([]any, 0, len(items))
		for _, item := range items {
			out = append(out, item.Object())
		}
		return out
	}
	requirementMap := func(items []intake.Requirement) *pyjson.Object {
		out := pyjson.NewObject()
		for _, item := range items {
			out.Set(item.Name, item.Spec)
		}
		return out
	}

	var result *pyjson.Object
	switch fn {
	case "parse_nvmrc":
		result = payload(requirementMap(deps.ParseNvmrc(root)), nil)
	case "parse_package_json":
		items, err := deps.ParsePackageJSON(root)
		result = payload(requirementMap(items), err)
	case "parse_pom":
		result = payload(requirementMap(deps.ParsePom(root)), nil)
	case "parse_gradle":
		result = payload(requirementMap(deps.ParseGradle(root)), nil)
	case "parse_dockerfiles":
		result = payload(requirementMap(deps.ParseDockerfiles(root)), nil)
	case "extract_requirements":
		items, err := deps.ExtractRequirements(&root)
		result = payload(requirements(items), err)
	case "version_tuple":
		result = payload(intListOrNilP310(intake.VersionTuple(golden.Str(c, "spec"))), nil)
	case "satisfied":
		have := golden.Value(c, "have")
		result = payload(intake.Satisfied(golden.Str(c, "need"), pyTextOrEmptyP310(have)), nil)
	case "is_absent":
		result = payload(intake.IsAbsent(golden.Str(c, "have")), nil)
	case "compare_requirements":
		reqs := []intake.Requirement{}
		for _, item := range golden.Arr(c, "reqs") {
			entry := golden.Obj(item)
			reqs = append(reqs, intake.Requirement{Name: golden.Str(entry, "name"),
				Spec: golden.Str(entry, "spec"), Source: golden.Str(entry, "source")})
		}
		rows := intake.CompareRequirements(reqs, golden.Obj(golden.Value(c, "runtimes")),
			golden.Obj(golden.Value(c, "tools")))
		result = payload(comparedP310(rows), nil)
	case "merge_requirements":
		rows := []intake.ComparedRequirement{}
		for _, item := range golden.Arr(c, "rows") {
			entry := golden.Obj(item)
			rows = append(rows, intake.ComparedRequirement{
				Name: golden.Str(entry, "name"), Need: golden.Str(entry, "need"),
				Have: golden.Str(entry, "have"), OK: golden.Bool(entry, "ok"),
				Advice: golden.Str(entry, "advice"), Source: golden.Str(entry, "source")})
		}
		result = payload(comparedP310(intake.MergeRequirements(rows)), nil)
	default:
		t.Fatalf("未知 fn：%s", fn)
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", *tree.calls))
}

func comparedP310(rows []intake.ComparedRequirement) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Object())
	}
	return out
}

func intListOrNilP310(value []int) any {
	if value == nil {
		return nil
	}
	out := make([]any, 0, len(value))
	for _, item := range value {
		out = append(out, item)
	}
	return out
}

// ── constants：常量表也是契约 ─────────────────────────────────────────────────

// TestIntentConstants 意图集合 / 占位词 / 三张关键词表 / 提示词逐字对账。
func TestIntentConstants(t *testing.T) {
	_, expected, err := golden.Load("intent")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	want := golden.Obj(golden.Value(expected, "constants"))
	if want == nil {
		t.Fatal("金标里没有 constants")
	}
	pairs := []struct {
		name string
		got  any
	}{
		{"INTENTS", stringsToAny(intake.Intents)},
		{"NULLISH", stringsToAny(sortedCopy(intake.Nullish))},
		{"DEBUG_KEYS", stringsToAny(intake.DebugKeys)},
		{"PREFLIGHT_KEYS", stringsToAny(intake.PreflightKeys)},
		{"DEPLOY_KEYS", stringsToAny(intake.DeployKeys)},
		{"LLM_PROMPT", intake.LLMPrompt},
	}
	for _, pair := range pairs {
		got := pyjson.CanonicalString(pair.got)
		expectedText := pyjson.CanonicalString(golden.Value(want, pair.name))
		if got != expectedText {
			t.Errorf("constants.%s 不一致\n  参考: %s\n  Go  : %s", pair.name,
				truncate(expectedText, 400), truncate(got, 400))
		}
	}
}

// TestDeployOptsConstants 端口范围 / compose 名字序对账。
//
// **三条正则不进这张表**：参考实现写的是 Python str 正则（`\s` / `\w` 是 Unicode 语义），
// Go 侧显式展开成 `pySpaceClass` / `[\p{L}\p{N}\p{M}\p{Pc}]` ⇒ 模式串**必然不同字面**。
// 它们的**行为**由用例钉住（`compose_host_port_ports_key_ideographic_space` 那条就是
// "全角空格也算 `\s`"的判据）。
func TestDeployOptsConstants(t *testing.T) {
	_, expected, err := golden.Load("deployopts")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	want := golden.Obj(golden.Value(expected, "constants"))
	if want == nil {
		t.Fatal("金标里没有 constants")
	}
	if got := pyjson.CanonicalString(intake.PortMin); got != pyjson.CanonicalString(golden.Value(want, "PORT_MIN")) {
		t.Errorf("PORT_MIN 不一致：Go=%s 参考=%s", got, pyjson.CanonicalString(golden.Value(want, "PORT_MIN")))
	}
	if got := pyjson.CanonicalString(intake.PortMax); got != pyjson.CanonicalString(golden.Value(want, "PORT_MAX")) {
		t.Errorf("PORT_MAX 不一致：Go=%s 参考=%s", got, pyjson.CanonicalString(golden.Value(want, "PORT_MAX")))
	}
	if got := pyjson.CanonicalString(stringsToAny(intake.ComposeNames)); got !=
		pyjson.CanonicalString(golden.Value(want, "COMPOSE_NAMES")) {
		t.Errorf("COMPOSE_NAMES 不一致：Go=%s 参考=%s", got,
			pyjson.CanonicalString(golden.Value(want, "COMPOSE_NAMES")))
	}
}

// TestEnvReqConstants 镜像表（`_IMAGE_KIND`）逐条对账；`_RT_KIND` 是参考实现里的死常量
// （全模块没人用）⇒ 按 `_SafeDict` 的先例不搬，只在金标的 note 里记一句。
func TestEnvReqConstants(t *testing.T) {
	_, expected, err := golden.Load("envreq")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	want := golden.Obj(golden.Value(expected, "constants"))
	if want == nil {
		t.Fatal("金标里没有 constants")
	}
	imageKind := golden.Obj(golden.Value(want, "IMAGE_KIND"))
	if imageKind == nil {
		t.Fatal("金标里没有 IMAGE_KIND")
	}
	for _, field := range imageKind.Fields() {
		got, present := intake.ImageKind[field.Key]
		if !present {
			t.Errorf("Go 侧 ImageKind 缺 %q", field.Key)
			continue
		}
		if got != pyTextP310(field.Value) {
			t.Errorf("ImageKind[%q] = %q，参考 %q", field.Key, got, pyTextP310(field.Value))
		}
	}
	if len(intake.ImageKind) != imageKind.Len() {
		t.Errorf("ImageKind 条数不一致：Go=%d 参考=%d", len(intake.ImageKind), imageKind.Len())
	}
	if golden.Bool(want, "RT_KIND_USED") {
		t.Errorf("参考实现的 `_RT_KIND` 竟然是活的 —— 那就要把它搬过来（现在登记的是死常量）")
	}
}

func stringsToAny(items []string) []any { return anyStrings(items) }

func sortedCopy(items []string) []string {
	out := append([]string{}, items...)
	sort.Strings(out)
	return out
}

// mapOfP310 把金标里的 JSON 对象折成 `map[string]any`（`ClassifyOptions.Config` 的形状）。
func mapOfP310(obj *pyjson.Object) map[string]any {
	if obj == nil {
		return nil
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}
