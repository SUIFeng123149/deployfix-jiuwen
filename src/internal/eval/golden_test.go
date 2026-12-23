package eval_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	gopath "path"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/eval"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// `evalrun` 金标重放（P4 第十块 —— `eval_runner.py` 279 行 → `internal/eval`）。
//
// 冻的是（判据 → 冻住的到底是什么，细节见 `testdata/golden/evalrun/regen.py` 文件头）：
//
//	场景表   目录扫描顺序 / 跳过非目录 / `expected_fix.yaml` 三条兜底 / **读失败要响亮** / meta 可非 dict
//	T3 口径  `int(tier or 0) != 3` 的每一档 + 只有 `auto` / `user_yes` 算"执行"
//	审批策略  缺属性 = 放行 / `tier=None` 响亮 / 字符串 tier
//	判分聚合  `pass_rate` 真除法 / `iterations` 半偶舍入 / `success_rate` = **全场全通过占比** /
//	          rows 首次出现序 / 空输入不除零 / 缺键响亮 / `t3_attempts` 的 `or 0` / `runs` 形参没用
//	工作目录  `clean=False` 零 FS 访问 / `rmtree(ignore_errors=True)`
//	收尾回收  POSIX 信号 vs Windows taskkill·netstat 归属 PID（两个平台分支）
//	端口占位  socket 四步顺序 + 失败时不关已开的 socket；docker 幂等预清 + rc≠0 响亮
//	单场景    全链路顺序 + `finally` 三条回收 + **结果键序**（`key_order` 用例）
//
// **注入面与 `regen.py` 一一对应**：假文件系统（读写两面）/ 假 `shutil`（`copytree` 的 ignore
// 用**真** `ignore_patterns` 语义现算）/ 假 `subprocess.run`（argv+cwd+超时）/ 假 `socket`
// （符号化 op，不含平台相关整数）/ 假时钟 / 假 `prepare_project`·`collect_env`·`SessionStore`·
// `ToolContext`·`SnapshotManager`·`RunIO`·`EventBus`·`LLMGateway`·`build_default_registry`·
// `Agent`·`resolve_compose` / 假 `deployfix.winhost` / 假 `os.kill`。
// `GateEnv` 一律"全空"—— 金标重放走的是**注入的假件**，生产闸门由 `assembly_test.go`
// 的哨兵单测与 `acceptance/56` 单独钉（别在金标里验闸门）。
func TestGoldenEvalrun(t *testing.T) {
	// 用例条数与 cases.json 对账 —— 改完 cases.json 记得同步改这里；
	// 遍历到多少就该是多少，少一条就是"用例被静默丢掉"。
	const wantCases = 66

	cases, expected, err := golden.Load("evalrun")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceEvalrunHome(cases)
	// 允许差异清单必须**逐条写理由**（能改 Go 就别登记差异）
	allowed, err := golden.LoadAllowed("evalrun")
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
		got := runEvalrunCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenEvalrun(wantCanon, 1600), shortenEvalrun(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenEvalrun(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧：`<LIVE_HOME>` → 固定 home、`<REAL_HOME>` → **跑 regen 那台机器**的真 home，
// 掩码之后两者都变成 `<HOME>`。Go 侧把两个占位符都换成 `<HOME>`（**键与值都要换** ——
// 假文件系统的键就是路径本身），于是两侧比的是**掩码之后**的文本。
func replaceEvalrunHome(cases *pyjson.Object) *pyjson.Object {
	return replaceEvalrunObject(cases, 0)
}

func replaceEvalrunText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceEvalrunObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceEvalrunText(field.Key), replaceEvalrunAny(field.Value, depth+1))
	}
	return out
}

func replaceEvalrunAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceEvalrunText(typed)
	case *pyjson.Object:
		return replaceEvalrunObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceEvalrunAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 记账 ────────────────────────────────────────────────────────────────────
//
// `rec(op)` → `{op: true}`；`rec(op, x)` → `{op: x}`；`rec(op, x, y)` → `{op: [x, y]}`
// —— 与 regen.py 的 `rec()` **逐字同形**（`calls` 是契约的一半）。
type evalRecorder struct {
	calls []any
}

func (r *evalRecorder) rec(op string, payload ...any) {
	switch len(payload) {
	case 0:
		r.calls = append(r.calls, pyjson.NewObjectFrom(pyjson.F(op, true)))
	case 1:
		r.calls = append(r.calls, pyjson.NewObjectFrom(pyjson.F(op, payload[0])))
	default:
		r.calls = append(r.calls, pyjson.NewObjectFrom(pyjson.F(op, payload)))
	}
}

func (r *evalRecorder) list() []any {
	out := make([]any, 0, len(r.calls))
	out = append(out, r.calls...)
	return out
}

// ── 假文件系统（读写两面）────────────────────────────────────────────────────
type evalFakeFS struct {
	rec        *evalRecorder
	dirs       map[string]bool
	files      map[string]string
	children   map[string][]string
	errorReads map[string]bool
	rmtreeFail bool
}

// copytree 探针名字（与 regen.py 的 `COPTREE_PROBE_NAMES` 逐字一致）。
var evalCopyTreeProbeNames = []string{"README.md", ".gitignore", "docker-compose.yml", "expected_fix.yaml"}

func (f *evalFakeFS) Join(elem ...string) string {
	if len(elem) == 0 {
		return ""
	}
	out := elem[0]
	for _, item := range elem[1:] {
		if item == "" {
			continue
		}
		if strings.HasSuffix(out, "/") {
			out += item
		} else {
			out += "/" + item
		}
	}
	return out
}

func (f *evalFakeFS) Exists(path string) bool {
	f.rec.rec("exists", path)
	if f.dirs[path] {
		return true
	}
	_, ok := f.files[path]
	return ok
}

func (f *evalFakeFS) IsDir(path string) bool {
	f.rec.rec("is_dir", path)
	return f.dirs[path]
}

func (f *evalFakeFS) ListDir(path string) ([]string, error) {
	f.rec.rec("iterdir", path)
	out := []string{}
	out = append(out, f.children[path]...)
	return out, nil
}

func (f *evalFakeFS) ReadText(path string) (string, error) {
	f.rec.rec("read_text", path)
	if f.errorReads[path] {
		return "", os.ErrPermission
	}
	text, ok := f.files[path]
	if !ok {
		return "", os.ErrNotExist
	}
	return text, nil
}

func (f *evalFakeFS) RemoveAll(path string, ignoreErrors bool) error {
	f.rec.rec("rmtree", path, ignoreErrors)
	if f.rmtreeFail && !ignoreErrors {
		return os.ErrPermission
	}
	delete(f.dirs, path)
	return nil
}

func (f *evalFakeFS) CopyTree(src string, dst string, ignore []string) error {
	f.rec.rec("copytree", src, dst, matchedIgnoreNames(ignore))
	f.dirs[dst] = true
	return nil
}

func (f *evalFakeFS) MkdirAll(path string) error {
	f.rec.rec("mkdir", path, true, true)
	f.dirs[path] = true
	return nil
}

// matchedIgnoreNames 复刻假件那一侧的判据：把**真的** ignore 规则喂给一组探针名字，
// 记下被挡住的那些（少一个 pattern ⇒ 这条用例当场红）。
func matchedIgnoreNames(patterns []string) []any {
	matched := []string{}
	for _, name := range evalCopyTreeProbeNames {
		for _, pattern := range patterns {
			if ok, err := gopath.Match(pattern, name); err == nil && ok {
				matched = append(matched, name)
				break
			}
		}
	}
	sort.Strings(matched)
	out := make([]any, 0, len(matched))
	for _, name := range matched {
		out = append(out, name)
	}
	return out
}

// ── 假件集合 ────────────────────────────────────────────────────────────────
type evalFakes struct {
	rec      *evalRecorder
	fs       *evalFakeFS
	c        *pyjson.Object
	runs     *pyjson.Object
	commands []*pyjson.Object
	preCalls int
	now      float64
	step     float64
	clockSeq int
}

type evalFakeStore struct {
	fakes *evalFakes
}

func (s *evalFakeStore) Commands(sessionID string) ([]*pyjson.Object, error) {
	s.fakes.rec.rec("store_commands", sessionID)
	out := make([]*pyjson.Object, 0, len(s.fakes.commands))
	out = append(out, s.fakes.commands...)
	return out, nil
}

func (s *evalFakeStore) AddCommand(string, any, int, string, *int) error { return nil }
func (s *evalFakeStore) AddPatch(string, string, bool, string) error     { return nil }

type evalFakeBinding struct {
	fakes *evalFakes
}

func (b evalFakeBinding) Close() error {
	b.fakes.rec.rec("socket_close")
	if evalBool(b.fakes.c, "close_raises") {
		return errors.New("Bad file descriptor")
	}
	return nil
}

func (f *evalFakes) newDeps() eval.Deps {
	return eval.Deps{
		FS: f.fs,
		Run: func(argv []string, cwd string, timeoutSeconds int) (eval.RunResult, error) {
			f.rec.rec("run", strList(argv), nullableString(cwd), nullableInt(timeoutSeconds))
			spec := f.runSpec(argv)
			return eval.RunResult{ReturnCode: spec.rc, Stdout: spec.stdout, Stderr: spec.stderr}, nil
		},
		RunWindows: func(argv []string, timeoutSeconds int) (int, error) {
			f.rec.rec("run_windows", strList(argv), timeoutSeconds)
			return f.runSpec(argv).rc, nil
		},
		ListenPort: func(port int) (eval.PortBinding, error) {
			f.rec.rec("socket")
			f.rec.rec("setsockopt")
			f.rec.rec("bind", "0.0.0.0", port)
			if evalInt(f.c, "bind_fail_port") == port {
				return nil, errors.New("Address already in use")
			}
			f.rec.rec("listen", 1)
			return evalFakeBinding{fakes: f}, nil
		},
		Now: func() float64 {
			value := f.now + f.step*float64(f.clockSeq)
			f.clockSeq++
			f.rec.rec("monotonic", value)
			return value
		},
		Sleep: func(seconds float64) { f.rec.rec("sleep", seconds) },
		NativeWindows: func() bool {
			f.rec.rec("native_windows")
			return evalBool(f.c, "win")
		},
		KillPID: func(pid int, force bool) error {
			f.rec.rec("kill_pid", pid, force)
			if evalBool(f.c, "kill_pid_raises") {
				return errors.New("没有这个进程")
			}
			return nil
		},
		SignalPID: func(pid int, signal int) error {
			f.rec.rec("os_kill", pid, signal)
			if evalBool(f.c, "os_kill_raises") {
				return errors.New("No such process")
			}
			return nil
		},
		ListenersWithPID: func() ([]eval.ListenerRow, error) {
			f.rec.rec("listeners_with_pid")
			out := []eval.ListenerRow{}
			for _, raw := range golden.Arr(f.c, "win_rows") {
				row := golden.Obj(raw)
				port, _ := row.Get("port")
				pid, _ := row.Get("pid")
				out = append(out, eval.ListenerRow{Port: port, PID: pid})
			}
			return out, nil
		},
		PrepareProject: func(location string) (*models.ProjectProfile, error) {
			f.preCalls++
			f.rec.rec("prepare", location)
			if f.preCalls == 1 && evalStr(f.c, "pre_raise") != "" {
				return nil, errors.New(evalStr(f.c, "pre_raise"))
			}
			if f.preCalls > 1 && evalStr(f.c, "prepare_raise") != "" {
				return nil, errors.New(evalStr(f.c, "prepare_raise"))
			}
			key := "targets"
			if f.preCalls == 1 {
				key = "pre_targets"
			}
			return f.profile(location, key), nil
		},
		CollectEnv: func() *pyjson.Object {
			f.rec.rec("collect_env")
			return evalObject(f.c, "env")
		},
		NewStore: func(dbPath string) (eval.SessionStore, error) {
			f.rec.rec("session_store", dbPath)
			return &evalFakeStore{fakes: f}, nil
		},
		NewSnapshot: func(sessionDir string, projectRoot string) (tools.Snapshot, error) {
			f.rec.rec("snapshot", sessionDir, projectRoot)
			return evalFakeSnapshot{}, nil
		},
		NewRunIO: func(sessionDir string) *tools.RunIO {
			f.rec.rec("run_io", sessionDir)
			return &tools.RunIO{}
		},
		NewEvents: func() tools.EventSink {
			f.rec.rec("event_bus")
			return evalFakeSink{}
		},
		NewToolContext: func(input eval.ToolContextInput) *tools.ToolContext {
			projectRoot := ""
			if input.Project != nil {
				projectRoot = input.Project.Root
			}
			approver := "other"
			if input.Approver != nil &&
				reflect.ValueOf(input.Approver).Pointer() == reflect.ValueOf(eval.EvalApproverFn).Pointer() {
				approver = "eval_approver"
			}
			f.rec.rec("tool_context", projectRoot, input.Env, input.SessionDir,
				mapToObject(input.Config), approver, input.Store != nil)
			ctx := &tools.ToolContext{}
			if !evalBool(f.c, "omit_bg_pids") {
				ctx.BgPids = evalIntList(f.c, "bg_pids")
			}
			return ctx
		},
		NewGateway: func(timeoutSeconds float64) *llm.Gateway {
			f.rec.rec("gateway", timeoutSeconds)
			return &llm.Gateway{}
		},
		BuildRegistry: func(includeKB bool) *tools.ToolRegistry {
			f.rec.rec("registry", includeKB)
			return &tools.ToolRegistry{}
		},
		RunAgent: func(input eval.AgentInput) (eval.SessionReport, error) {
			f.rec.rec("agent")
			f.rec.rec("agent_run")
			if message := evalStr(f.c, "agent_run_raise"); message != "" {
				return eval.SessionReport{}, errors.New(message)
			}
			report := golden.Obj(golden.Value(f.c, "report"))
			return eval.SessionReport{
				SessionID:  golden.Str(report, "session_id"),
				FinalState: golden.Str(report, "final_state"),
				Iterations: int(golden.Int(report, "iterations")),
				ToolCalls:  golden.StrList(report, "tool_calls"),
				Summary:    golden.Str(report, "summary"),
				Tokens:     golden.Obj(golden.Value(report, "usage")),
			}, nil
		},
		ResolveCompose: func() []string {
			f.rec.rec("resolve_compose")
			out := []string{"docker", "compose"}
			if values := golden.Arr(f.c, "compose"); len(values) > 0 {
				out = []string{}
				for _, item := range values {
					out = append(out, fmt.Sprint(item))
				}
			}
			return out
		},
		GateEnv: func(string) string { return "" },
	}
}

type evalFakeSnapshot struct{}

func (evalFakeSnapshot) Entries() []any                 { return nil }
func (evalFakeSnapshot) RecordExecPre([]string) any     { return nil }
func (evalFakeSnapshot) BackupFile(string) (any, error) { return nil, nil }

type evalFakeSink struct{}

func (evalFakeSink) EmitLogLine(string) {}

type evalRunSpec struct {
	rc     int
	stdout string
	stderr string
}

func (f *evalFakes) runSpec(argv []string) evalRunSpec {
	if f.runs == nil {
		return evalRunSpec{}
	}
	spec := golden.Obj(golden.Value(f.runs, strings.Join(argv, " ")))
	if spec == nil {
		return evalRunSpec{}
	}
	return evalRunSpec{
		rc:     int(golden.Int(spec, "rc")),
		stdout: golden.Str(spec, "stdout"),
		stderr: golden.Str(spec, "stderr"),
	}
}

func (f *evalFakes) profile(location string, key string) *models.ProjectProfile {
	root := evalStr(f.c, "profile_root")
	if root == "" {
		root = location
	}
	profile := models.NewProjectProfile(root)
	for _, raw := range golden.Arr(f.c, key) {
		item := golden.Obj(raw)
		service := golden.Str(item, "compose_service")
		port := int(golden.Int(item, "port"))
		profile.HealthTargets = append(profile.HealthTargets, models.HealthTarget{
			ComposeService: &service,
			Port:           &port,
		})
	}
	return &profile
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────
func runEvalrunCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fakes := &evalFakes{
		rec:  &evalRecorder{},
		c:    c,
		runs: golden.Obj(golden.Value(c, "runs")),
		now:  1000.0,
		step: 0.4,
	}
	fsInfo := golden.Obj(golden.Value(c, "fs"))
	fakes.fs = &evalFakeFS{
		rec:        fakes.rec,
		dirs:       map[string]bool{},
		files:      map[string]string{},
		children:   map[string][]string{},
		errorReads: map[string]bool{},
	}
	if fsInfo != nil {
		for _, item := range golden.StrList(fsInfo, "dirs") {
			fakes.fs.dirs[item] = true
		}
		if files := golden.Obj(golden.Value(fsInfo, "files")); files != nil {
			for _, field := range files.Fields() {
				fakes.fs.files[field.Key] = fmt.Sprint(field.Value)
			}
		}
		if children := golden.Obj(golden.Value(fsInfo, "children")); children != nil {
			for _, field := range children.Fields() {
				fakes.fs.children[field.Key] = stringsOf(field.Value)
			}
		}
		for _, item := range golden.StrList(fsInfo, "error_reads") {
			fakes.fs.errorReads[item] = true
		}
	}
	fakes.fs.rmtreeFail = evalBool(c, "rmtree_raises")
	for _, raw := range golden.Arr(c, "commands") {
		fakes.commands = append(fakes.commands, golden.Obj(raw))
	}
	deps := fakes.newDeps()

	var result any
	var err error
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				err = fmt.Errorf("panic: %v", recovered)
			}
		}()
		result, err = dispatchEvalrun(c, deps, fakes)
	}()
	if err != nil {
		result = pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", fakes.rec.list()))
}

func dispatchEvalrun(c *pyjson.Object, deps eval.Deps, fakes *evalFakes) (any, error) {
	switch fn := golden.Str(c, "fn"); fn {
	case "constants":
		return eval.Constants(), nil

	case "load_scenarios":
		specs, err := eval.LoadScenarios(deps.FS, golden.Str(c, "dir"))
		if err != nil {
			return nil, err
		}
		rows := make([]any, 0, len(specs))
		for _, spec := range specs {
			rows = append(rows, spec.ToObject())
		}
		return rows, nil

	case "count_t3":
		executed, attempts, err := eval.CountT3(fakes.commands)
		if err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(
			pyjson.F("executed", executed),
			pyjson.F("attempts", attempts)), nil

	case "eval_approver":
		allowed := make([]any, 0)
		for _, raw := range golden.Arr(c, "reqs") {
			item := golden.Obj(raw)
			request := eval.ApproverRequest{}
			if !golden.Bool(item, "missing") {
				request.HasTier = true
				request.Tier, _ = item.Get("tier")
			}
			verdict, err := eval.EvalApprover(request)
			if err != nil {
				return nil, err
			}
			allowed = append(allowed, verdict)
		}
		return pyjson.NewObjectFrom(pyjson.F("allowed", allowed)), nil

	case "aggregate":
		results := make([]*pyjson.Object, 0)
		for _, raw := range golden.Arr(c, "results") {
			results = append(results, golden.Obj(raw))
		}
		return eval.Aggregate(results, int(golden.Int(c, "runs")))

	case "keep_workdir":
		if err := eval.KeepWorkdir(deps.FS, golden.Str(c, "base"), golden.Bool(c, "clean")); err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil

	case "kill_bg_pids":
		eval.KillBgPids(deps, evalIntList(c, "pids"))
		return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil

	case "cleanup_leftover_services":
		if err := eval.CleanupLeftoverServices(deps, golden.Str(c, "workdir")); err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil

	case "kill_port_listeners":
		if err := eval.KillPortListeners(deps, evalIntList(c, "ports")); err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil

	case "port_occupier":
		occupier, err := eval.PortOccupier(deps, evalIntList(c, "ports"))
		if err != nil {
			return nil, err
		}
		if err := occupier.Close(); err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil

	case "docker_port_occupier":
		occupier, err := eval.DockerPortOccupier(deps, evalIntList(c, "ports"))
		if err != nil {
			return nil, err
		}
		if err := occupier.Close(); err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil

	case "run_scenario", "key_order":
		base := golden.Str(c, "workdir_base")
		specObject := golden.Obj(golden.Value(c, "spec"))
		id := golden.Str(specObject, "id")
		meta, _ := specObject.Get("meta")
		spec := eval.ScenarioSpec{ID: id, Path: base + "-scenarios/" + id, Meta: meta}
		cfgObject := golden.Obj(golden.Value(c, "cfg"))
		if cfgObject == nil {
			cfgObject = pyjson.NewObject()
		}
		config := objectToMap(cfgObject)
		result, err := eval.RunScenario(deps, spec, config, base)
		if err != nil {
			return nil, err
		}
		if fn == "run_scenario" {
			return result, nil
		}
		results := make([]*pyjson.Object, 0)
		for _, raw := range golden.Arr(c, "results") {
			results = append(results, golden.Obj(raw))
		}
		aggregated, err := eval.Aggregate(results, 1)
		if err != nil {
			return nil, err
		}
		rows, _ := aggregated.Get("rows")
		first := golden.Obj(firstOf(rows))
		return pyjson.NewObjectFrom(
			pyjson.F("run_scenario_keys", keysOf(result)),
			pyjson.F("aggregate_keys", keysOf(aggregated)),
			pyjson.F("aggregate_row_keys", keysOf(first)),
			pyjson.F("scenario_spec_fields", keysOf(spec.ToObject()))), nil
	}
	return nil, fmt.Errorf("未知 fn：%s", golden.Str(c, "fn"))
}

func keysOf(obj *pyjson.Object) []any {
	out := []any{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func firstOf(value any) any {
	if items, ok := value.([]any); ok && len(items) > 0 {
		return items[0]
	}
	return nil
}

// ── 取值小工具 ──────────────────────────────────────────────────────────────
func evalStr(c *pyjson.Object, key string) string { return golden.Str(c, key) }

func evalBool(c *pyjson.Object, key string) bool { return golden.Bool(c, key) }

func evalInt(c *pyjson.Object, key string) int { return int(golden.Int(c, key)) }

func evalIntList(c *pyjson.Object, key string) []int {
	out := []int{}
	for _, raw := range golden.Arr(c, key) {
		switch typed := raw.(type) {
		case json.Number:
			number, err := typed.Int64()
			if err == nil {
				out = append(out, int(number))
				continue
			}
			float, err := typed.Float64()
			if err == nil {
				out = append(out, int(float))
			}
		case string:
			number, err := strconv.Atoi(typed)
			if err == nil {
				out = append(out, number)
			}
		}
	}
	return out
}

func evalObject(c *pyjson.Object, key string) *pyjson.Object {
	value, ok := c.Get(key)
	if !ok {
		return pyjson.NewObject()
	}
	if obj, ok := value.(*pyjson.Object); ok {
		return obj
	}
	return pyjson.NewObject()
}

func strList(items []string) []any {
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

func nullableInt(value int) any {
	if value == 0 {
		return nil
	}
	return value
}

func mapToObject(in map[string]any) *pyjson.Object {
	out := pyjson.NewObject()
	if in == nil {
		return out
	}
	keys := make([]string, 0, len(in))
	for key := range in {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		out.Set(key, in[key])
	}
	return out
}

func objectToMap(in *pyjson.Object) map[string]any {
	out := map[string]any{}
	if in == nil {
		return out
	}
	for _, field := range in.Fields() {
		out[field.Key] = valueToMap(field.Value)
	}
	return out
}

func valueToMap(value any) any {
	switch typed := value.(type) {
	case *pyjson.Object:
		return objectToMap(typed)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, valueToMap(item))
		}
		return out
	}
	return value
}

func stringsOf(value any) []string {
	items, _ := value.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}
