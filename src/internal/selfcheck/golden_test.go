package selfcheck_test

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pyyaml"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/toolchain"
)

// `preflight/selfcheck.py`（923 行）金标重放（P2 第二十二块）。
//
// 冻的是**部署前自检的三态结论**与**自动修复的每一条动作**（`prompt.md` §4.1 的 P2 行）：
//
//  1. `block` / `warn` / `ok` 的**判据**逐字照抄（哪些情况阻断部署、哪些只是告警）；
//  2. 自动修复的**建议文案**逐字（用户复制出去执行的就是它）；
//  3. **等待窗口的轮询次数**（假时钟把 `time` / `sleep` 也写进 `calls`）；
//  4. 拉镜像的候选源顺序 / 单次超时 / NO_PROXY 重试 / 失败原因前 3 条；
//  5. 改 compose 端口的两处**逐字细节**（`published:` 行连换行一起吃掉、`- 8080:` 的前向断言）；
//  6. `Report` 的**顺序**（checks 是数组 → 顺序在 JSON 里保得住）。
//
// **注入面**（与 regen 侧一一对应）：假子进程（argv + 超时 + env + stream 逐字进 `calls`）/
// 假 environ / 假 which / **假时钟** / 假平台 / 假文件系统（读写两面 + rglob + exists）/
// 假出网（`ProbeLLM`）/ 假 container_env / 假 compose / 假 detect_local_kind / 假 toolchain
// （GetSpec / ResolveTool / JavaPlan / InstallTool / PrepareContainerShim）。
// `GateEnv` 一律"全开"—— 金标重放走的是**注入的假件**，生产闸门由 `assembly_test.go`
// 的哨兵单测单独钉。
func TestGoldenSelfcheck(t *testing.T) {
	cases, expected, err := golden.Load("selfcheck")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = liveHomeReplace(cases)
	allowed, err := golden.LoadAllowed("selfcheck")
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
		got := runSelfcheckCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, shortenSC(wantCanon, 1600),
				shortenSC(gotCanon, 1600))
		}
	}
	if seen != 144 {
		t.Errorf("金标里共有 144 条用例，实际遍历到 %d 条", seen)
	}
}

func shortenSC(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// TestSelfcheckConstants 常量表也是契约（三态取值 / 图标 / 容器形态集合）。
func TestSelfcheckConstants(t *testing.T) {
	_, expected, err := golden.Load("selfcheck")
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
	got := selfcheckConstants()
	for _, field := range want.Fields() {
		value, present := got.Get(field.Key)
		if !present {
			t.Errorf("常量表缺了 %s（金标里有）", field.Key)
			continue
		}
		if pyjson.CanonicalString(value) != pyjson.CanonicalString(field.Value) {
			t.Errorf("常量 %s 与参考实现不一致\n  参考: %s\n  Go  : %s", field.Key,
				pyjson.CanonicalString(field.Value), pyjson.CanonicalString(value))
		}
	}
	if got.Len() != want.Len() {
		t.Errorf("常量表的键数不一致：got %d want %d", got.Len(), want.Len())
	}
}

func selfcheckConstants() *pyjson.Object {
	forms := append([]string{}, selfcheck.ContainerForms...)
	sort.Strings(forms)
	icon := pyjson.NewObjectFrom(
		pyjson.F(selfcheck.OK, selfcheck.Icon[selfcheck.OK]),
		pyjson.F(selfcheck.WARN, selfcheck.Icon[selfcheck.WARN]),
		pyjson.F(selfcheck.BLOCK, selfcheck.Icon[selfcheck.BLOCK]),
	)
	return pyjson.NewObjectFrom(
		pyjson.F("ok", selfcheck.OK), pyjson.F("warn", selfcheck.WARN),
		pyjson.F("block", selfcheck.BLOCK), pyjson.F("icon", icon),
		pyjson.F("container_forms", stringsToAny(forms)),
	)
}

// TestCheckObjectKeyOrder 顺序类契约：`Check` 的七个字段顺序 = 数据类声明序
// （CLI 表格 / HTTP 响应体都按它渲染）。`CanonicalString` 会抹平键序（§10.4 第 107 条），
// 所以这条**必须**单独存在。
func TestCheckObjectKeyOrder(t *testing.T) {
	got := selfcheck.Check{Key: "k", Title: "t", Status: selfcheck.OK, Detail: "d",
		Fix: "f", Fixed: true, Manual: true}.ToObject()
	want := []string{"key", "title", "status", "detail", "fix", "fixed", "manual"}
	assertFieldOrder(t, "Check", got, want)
}

// TestReportObjectKeyOrder 同上（`Report` 的六个键）。
func TestReportObjectKeyOrder(t *testing.T) {
	report := &selfcheck.Report{}
	report.Add(selfcheck.Check{Key: "k", Title: "t", Status: selfcheck.BLOCK, Manual: true})
	got := report.ToObject()
	want := []string{"checks", "blocked", "counts", "summary", "fixed", "manual"}
	assertFieldOrder(t, "Report", got, want)
	if got.Len() != len(want) {
		t.Errorf("Report 的键数变了：got %d want %d", got.Len(), len(want))
	}
}

// TestReportCountsKeyOrder 计数表的键序是 `{ok, warn, block}`（未知状态追加在后面）。
func TestReportCountsKeyOrder(t *testing.T) {
	report := &selfcheck.Report{}
	report.Add(selfcheck.Check{Key: "a", Status: selfcheck.WARN})
	report.Add(selfcheck.Check{Key: "b", Status: selfcheck.OK})
	report.Add(selfcheck.Check{Key: "c", Status: "future"})
	assertFieldOrder(t, "Counts", report.Counts(), []string{"ok", "warn", "block", "future"})
}

// TestSummaryText 一句话总结的逐字契约（图标 + 三个计数 + 已修复/需人工后缀）。
func TestSummaryText(t *testing.T) {
	report := &selfcheck.Report{}
	report.Add(selfcheck.Check{Key: "a", Title: "A", Status: selfcheck.OK, Fixed: true})
	report.Add(selfcheck.Check{Key: "b", Title: "B", Status: selfcheck.WARN})
	report.Add(selfcheck.Check{Key: "c", Title: "C", Status: selfcheck.BLOCK, Manual: true})
	want := "✔ 1 通过 / ⚠ 1 警告 / ✖ 1 阻断｜已自动修复 1 项｜需人工 1 项"
	if got := report.Summary(); got != want {
		t.Errorf("Summary 不一致\n  参考: %s\n  Go  : %s", want, got)
	}
}

func assertFieldOrder(t *testing.T, name string, obj *pyjson.Object, want []string) {
	t.Helper()
	fields := obj.Fields()
	got := make([]string, 0, len(fields))
	for _, field := range fields {
		got = append(got, field.Key)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s 的键序不一致\n  参考: %v\n  Go  : %v", name, want, got)
	}
}

// ── 逐条用例分发（与 regen 的 `DISPATCH` 一一对应）──────────────────────────

func runSelfcheckCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fake := newSCFake(t, c)
	fn := golden.Str(c, "fn")
	result, calls := dispatchSC(t, fake, c, fn)
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", maskSC(calls)),
	)
}

func dispatchSC(t *testing.T, f *scFake, c *pyjson.Object, fn string) (any, []any) {
	t.Helper()
	deps := f.deps()
	switch fn {
	case "run":
		code, out := selfcheck.Run(deps, scStrList(c, "argv"), int(scIntOr(c, "timeout", 15)),
			scEnvOf(c), golden.Bool(c, "stream"))
		return pyjson.NewObjectFrom(pyjson.F("rc", code), pyjson.F("out", out)), f.callsAny()
	case "probe_ollama":
		status, body := selfcheck.ProbeOllama(deps, golden.Str(c, "base_url"),
			scFloatOr(c, "timeout", 2.0))
		return pyjson.NewObjectFrom(pyjson.F("status", status), pyjson.F("body", body)), f.callsAny()
	case "compose_facts":
		ports, images := selfcheck.ComposeFacts(deps, golden.Str(c, "compose_path"))
		return pyjson.NewObjectFrom(pyjson.F("ports", scInts(ports)),
			pyjson.F("images", stringsToAny(images))), f.callsAny()
	case "mirror_ref":
		ref := selfcheck.MirrorRef(golden.Str(c, "image"), golden.Str(c, "mirror"))
		return pyjson.NewObjectFrom(pyjson.F("ref", ref)), f.callsAny()
	case "registry_candidates":
		refs := selfcheck.RegistryCandidates(golden.Str(c, "image"), scStrList(c, "mirrors"))
		return pyjson.NewObjectFrom(pyjson.F("refs", stringsToAny(refs))), f.callsAny()
	case "next_free_port":
		used := map[int]bool{}
		for _, item := range golden.Arr(c, "used") {
			used[int(asInt(item))] = true
		}
		port := selfcheck.NextFreePort(int(golden.Int(c, "start")), used)
		return pyjson.NewObjectFrom(pyjson.F("port", port)), f.callsAny()
	case "remap_port":
		ok := selfcheck.RemapComposePort(deps, golden.Str(c, "compose_path"),
			int(golden.Int(c, "old")), int(golden.Int(c, "new")))
		return pyjson.NewObjectFrom(pyjson.F("ok", ok)), f.callsAny()
	case "sync_meta":
		mapping := []selfcheck.PortPair{}
		for _, raw := range golden.Arr(c, "mapping") {
			pair := golden.Arr(pyjson.NewObjectFrom(pyjson.F("v", raw)), "v")
			mapping = append(mapping, selfcheck.PortPair{Old: int(asInt(pair[0])),
				New: int(asInt(pair[1]))})
		}
		root := golden.Str(c, "root")
		selfcheck.SyncMetaPorts(deps, root, mapping)
		path := strings.TrimRight(root, "/") + "/.deployfix-scaffold.json"
		var meta any
		if text, present := f.files[path]; present {
			meta = text
		}
		return pyjson.NewObjectFrom(pyjson.F("meta", meta)), f.callsAny()
	case "start_docker":
		started, why := selfcheck.StartDocker(deps, int(golden.Int(c, "wait_s")), f.say)
		return pyjson.NewObjectFrom(pyjson.F("started", started), pyjson.F("why", why),
			pyjson.F("progress", stringsToAny(f.progress))), f.callsAny()
	case "pull_image":
		ok, why := selfcheck.PullImage(deps, golden.Str(c, "image"), int(scIntOr(c, "timeout", 600)),
			golden.Str(c, "proxy"), scStrList(c, "mirrors"), f.say)
		return pyjson.NewObjectFrom(pyjson.F("ok", ok), pyjson.F("why", why),
			pyjson.F("progress", stringsToAny(f.progress))), f.callsAny()
	case "check_files":
		root := ""
		if golden.Has(c, "root") {
			root = golden.Str(c, "root")
		}
		checks := selfcheck.CheckFiles(deps, root, scBoolOr(c, "auto_fix", true))
		return pyjson.NewObjectFrom(pyjson.F("checks", scChecks(checks))), f.callsAny()
	case "model_available":
		ok, hit := selfcheck.ModelAvailable(golden.Str(c, "wanted"), scStrList(c, "ids"))
		return pyjson.NewObjectFrom(pyjson.F("ok", ok), pyjson.F("hit", hit)), f.callsAny()
	case "effective_key":
		provider := golden.Obj(golden.Value(c, "provider"))
		key := selfcheck.EffectiveAPIKey(provider, golden.Str(c, "env_key"))
		return pyjson.NewObjectFrom(pyjson.F("key", key)), f.callsAny()
	case "check_llm":
		check := selfcheck.CheckLLM(deps, scObjectToMap(golden.Obj(golden.Value(c, "config"))),
			golden.Str(c, "env_key"))
		return pyjson.NewObjectFrom(pyjson.F("check", check.ToObject())), f.callsAny()
	case "check_toolchain":
		checks := selfcheck.CheckToolchain(deps, golden.Str(c, "root"),
			scObjectToMap(golden.Obj(golden.Value(c, "config"))), scBoolOr(c, "auto_fix", true),
			selfcheck.ToolGates{Install: true, Shim: true}, f.say)
		return pyjson.NewObjectFrom(pyjson.F("checks", scChecks(checks)),
			pyjson.F("progress", stringsToAny(f.progress))), f.callsAny()
	case "check_java":
		checks := selfcheck.CheckJava(deps, golden.Str(c, "root"),
			scObjectToMap(golden.Obj(golden.Value(c, "config"))), scBoolOr(c, "auto_fix", true),
			selfcheck.ToolGates{Install: true, Shim: true}, f.say)
		return pyjson.NewObjectFrom(pyjson.F("checks", scChecks(checks)),
			pyjson.F("progress", stringsToAny(f.progress))), f.callsAny()
	case "needs_containers":
		needed := selfcheck.NeedsLinuxContainers(deps, golden.Str(c, "deploy_method"),
			golden.Bool(c, "compose_required"), golden.Str(c, "compose_path"),
			scStrList(c, "images"))
		return pyjson.NewObjectFrom(pyjson.F("needed", needed)), f.callsAny()
	case "selfcheck":
		report := selfcheck.RunSelfCheck(deps, f.options(c))
		return pyjson.NewObjectFrom(pyjson.F("report", report.ToObject()),
			pyjson.F("progress", stringsToAny(f.progress))), f.callsAny()
	case "constants":
		return selfcheckConstants(), f.callsAny()
	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil, nil
	}
}

// ── 假件 ────────────────────────────────────────────────────────────────────

type scRun struct {
	code   int
	stdout string
	stderr string
}

type scFake struct {
	t *testing.T

	calls    []*pyjson.Object
	progress []string

	which    map[string]string
	environ  map[string]string
	platform string

	files      map[string]string
	dirs       map[string]bool
	glob       map[string][]string
	unreadable map[string]bool
	unwritable map[string]bool

	runs     map[string]scRun
	runRaise map[string]string
	runSeq   map[string][]scRun
	runSeen  map[string]int

	httpxStatus int
	httpxText   string
	httpxRaise  bool

	cenv          *containerenv.Env
	launchStarted bool
	launchWhy     string

	composeProbe  compose.Probe
	composeReason string

	kind              string
	specs             map[string]*toolchain.Spec
	supportedVersions []string
	resolves          map[string]*toolchain.Plan
	resolveMissing    map[string]bool
	javaPlan          *pyjson.Object
	javaPlanRaise     string

	installOK   bool
	installDest string
	installErr  string
	shimRaise   bool

	clock float64
}

func newSCFake(t *testing.T, c *pyjson.Object) *scFake {
	t.Helper()
	f := &scFake{
		t: t, which: map[string]string{}, environ: map[string]string{},
		platform: scStrOr(c, "platform", "linux"),
		files:    map[string]string{}, dirs: map[string]bool{}, glob: map[string][]string{},
		unreadable: map[string]bool{}, unwritable: map[string]bool{},
		runs: map[string]scRun{}, runRaise: map[string]string{}, runSeq: map[string][]scRun{},
		runSeen: map[string]int{},
		kind:    scStrOr(c, "detect_kind", "unknown"),
		specs:   map[string]*toolchain.Spec{}, resolves: map[string]*toolchain.Plan{},
		resolveMissing: map[string]bool{},
		clock:          scFloatOr(c, "now", 0),
	}
	if table := golden.Obj(golden.Value(c, "supported_versions")); table != nil {
		f.supportedVersions = scStrList(table, "versions")
	}
	if table := golden.Obj(golden.Value(c, "which")); table != nil {
		for _, field := range table.Fields() {
			f.which[field.Key] = asString(field.Value)
		}
	}
	if table := golden.Obj(golden.Value(c, "environ")); table != nil {
		for _, field := range table.Fields() {
			f.environ[field.Key] = asString(field.Value)
		}
	}
	if table := golden.Obj(golden.Value(c, "fs")); table != nil {
		if files := golden.Obj(golden.Value(table, "files")); files != nil {
			for _, field := range files.Fields() {
				f.files[field.Key] = asString(field.Value)
			}
		}
		for _, raw := range golden.Arr(table, "dirs") {
			f.dirs[asString(raw)] = true
		}
		if entries := golden.Obj(golden.Value(table, "glob")); entries != nil {
			for _, field := range entries.Fields() {
				items := []string{}
				for _, raw := range golden.Arr(pyjson.NewObjectFrom(pyjson.F("v", field.Value)), "v") {
					items = append(items, asString(raw))
				}
				f.glob[field.Key] = items
			}
		}
		for _, raw := range golden.Arr(table, "unreadable") {
			f.unreadable[asString(raw)] = true
		}
		for _, raw := range golden.Arr(table, "unwritable") {
			f.unwritable[asString(raw)] = true
		}
	}
	if table := golden.Obj(golden.Value(c, "runs")); table != nil {
		for _, field := range table.Fields() {
			f.runs[field.Key] = scRunOf(golden.Obj(field.Value))
		}
	}
	if table := golden.Obj(golden.Value(c, "run_raise")); table != nil {
		for _, field := range table.Fields() {
			f.runRaise[field.Key] = asString(field.Value)
		}
	}
	if table := golden.Obj(golden.Value(c, "run_seq")); table != nil {
		for _, field := range table.Fields() {
			items := []scRun{}
			for _, raw := range golden.Arr(pyjson.NewObjectFrom(pyjson.F("v", field.Value)), "v") {
				items = append(items, scRunOf(golden.Obj(raw)))
			}
			f.runSeq[field.Key] = items
		}
	}
	if table := golden.Obj(golden.Value(c, "httpx")); table != nil {
		f.httpxStatus = int(golden.Int(table, "status"))
		f.httpxText = golden.Str(table, "text")
	}
	f.httpxRaise = golden.Str(c, "httpx_raise") != ""
	f.cenv = cenvOf(golden.Obj(golden.Value(c, "cenv")))
	if launch := golden.Obj(golden.Value(c, "launch_desktop")); launch != nil {
		f.launchStarted = golden.Bool(launch, "started")
		f.launchWhy = golden.Str(launch, "why")
	}
	if probe := golden.Obj(golden.Value(c, "probe_compose")); probe != nil {
		f.composeProbe = compose.Probe{
			Cmd: scStrList(probe, "cmd"), Label: golden.Str(probe, "label"),
			Version: golden.Str(probe, "version"), Detected: golden.Bool(probe, "detected"),
		}
	}
	f.composeReason = golden.Str(c, "compose_reason")
	if table := golden.Obj(golden.Value(c, "specs")); table != nil {
		for _, field := range table.Fields() {
			f.specs[field.Key] = specOf(golden.Obj(field.Value))
		}
	}
	if table := golden.Obj(golden.Value(c, "resolves")); table != nil {
		for _, field := range table.Fields() {
			if text, ok := field.Value.(string); ok && text == "missing" {
				f.resolveMissing[field.Key] = true
				continue
			}
			row := golden.Obj(field.Value)
			f.resolves[field.Key] = &toolchain.Plan{
				Key: golden.Str(row, "key"), Title: golden.Str(row, "title"),
				Kind: golden.Str(row, "kind"), Detail: golden.Str(row, "detail"),
			}
		}
	}
	f.javaPlan = golden.Obj(golden.Value(c, "java_plan"))
	f.javaPlanRaise = golden.Str(c, "java_plan_raise")
	if install := golden.Obj(golden.Value(c, "install")); install != nil {
		f.installOK = golden.Bool(install, "ok")
		f.installDest = golden.Str(install, "dest")
		f.installErr = golden.Str(install, "error")
	}
	if shim := golden.Obj(golden.Value(c, "shim")); shim != nil {
		f.shimRaise = golden.Bool(shim, "raise")
	}
	return f
}

func scRunOf(row *pyjson.Object) scRun {
	if row == nil {
		return scRun{}
	}
	return scRun{code: int(golden.Int(row, "rc")), stdout: golden.Str(row, "stdout"),
		stderr: golden.Str(row, "stderr")}
}

func cenvOf(row *pyjson.Object) *containerenv.Env {
	env := &containerenv.Env{}
	if row == nil {
		return env
	}
	env.State = golden.Str(row, "state")
	env.Headline = golden.Str(row, "headline")
	env.Detail = golden.Str(row, "detail")
	env.Steps = scStrList(row, "steps")
	env.OSType = golden.Str(row, "ostype")
	env.ServerVersion = golden.Str(row, "server_version")
	env.DaemonOK = golden.Bool(row, "daemon_ok")
	env.DockerCLI = golden.Bool(row, "docker_cli")
	env.DesktopPath = golden.Str(row, "desktop_path")
	return env
}

func specOf(row *pyjson.Object) *toolchain.Spec {
	spec := &toolchain.Spec{}
	if row == nil {
		return spec
	}
	spec.Key = golden.Str(row, "key")
	spec.Title = golden.Str(row, "title")
	spec.Version = golden.Str(row, "version")
	spec.Executable = golden.Str(row, "executable")
	spec.ContainerImage = golden.Str(row, "container_image")
	for _, raw := range golden.Arr(row, "version_urls") {
		pair := golden.Arr(pyjson.NewObjectFrom(pyjson.F("v", raw)), "v")
		spec.VersionURLs = append(spec.VersionURLs,
			toolchain.VersionURLs{Version: asString(pair[0])})
	}
	return spec
}

func (f *scFake) say(message string) { f.progress = append(f.progress, message) }

func (f *scFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *scFake) callsAny() []any {
	out := make([]any, 0, len(f.calls))
	for _, item := range f.calls {
		out = append(out, item)
	}
	return out
}

func (f *scFake) options(c *pyjson.Object) selfcheck.Options {
	opts := selfcheck.DefaultOptions()
	opts.ProjectRoot = golden.Str(c, "project_root")
	opts.Config = scObjectToMap(golden.Obj(golden.Value(c, "config")))
	opts.ComposePath = golden.Str(c, "compose_path")
	opts.Images = scStrList(c, "images")
	for _, raw := range golden.Arr(c, "ports") {
		opts.Ports = append(opts.Ports, int(asInt(raw)))
	}
	opts.MemMB = int(golden.Int(c, "mem_mb"))
	opts.DiskGB = scFloatOr(c, "disk_gb", 0)
	opts.ComposeRequired = golden.Bool(c, "compose_required")
	opts.AutoFix = scBoolOr(c, "auto_fix", true)
	opts.AutoPull = scBoolOr(c, "auto_pull", true)
	opts.AutoRemapPorts = scBoolOr(c, "auto_remap_ports", true)
	opts.AutoStartDocker = scBoolOr(c, "auto_start_docker", true)
	opts.AutoInstallTools = scBoolOr(c, "auto_install_tools", true)
	if golden.Has(c, "pull_timeout_s") {
		opts.PullTimeoutS = int(golden.Int(c, "pull_timeout_s"))
	}
	if golden.Has(c, "daemon_wait_s") {
		opts.DaemonWaitS = int(golden.Int(c, "daemon_wait_s"))
	}
	opts.Mirrors = scStrList(c, "mirrors")
	opts.Platform = golden.Str(c, "platform")
	opts.DeployMethod = golden.Str(c, "deploy_method")
	opts.DeployMode = scStrOr(c, "deploy_mode", "auto")
	opts.LocalViable = golden.Bool(c, "local_viable")
	opts.Progress = f.say
	if env := golden.Obj(golden.Value(c, "env")); env != nil {
		opts.Env = selfcheck.EnvFacts{EnvKind: golden.Str(env, "env_kind"),
			ProxyEnv: golden.Str(env, "proxy_env")}
		if golden.Has(env, "free_mem_mb") && golden.Value(env, "free_mem_mb") != nil {
			value := int(golden.Int(env, "free_mem_mb"))
			opts.Env.FreeMemMB = &value
		}
		if golden.Has(env, "disk_free_gb") && golden.Value(env, "disk_free_gb") != nil {
			value := scFloatOr(env, "disk_free_gb", 0)
			opts.Env.DiskFreeGB = &value
		}
		for _, raw := range golden.Arr(env, "ports_in_use") {
			opts.Env.PortsInUse = append(opts.Env.PortsInUse, int(asInt(raw)))
		}
	}
	return opts
}

func (f *scFake) deps() selfcheck.Deps {
	return selfcheck.Deps{
		Proc:  f.proc,
		Which: func(name string) string { f.record(pyjson.F("which", name)); return f.which[name] },
		Sleep: func(seconds float64) { f.record(pyjson.F("sleep", seconds)); f.clock += seconds },
		Now:   func() float64 { f.record(pyjson.F("time", f.clock)); return f.clock },
		ProbeLLM: func(url string, timeoutSeconds float64) (int, string) {
			timeout := any(timeoutSeconds)
			// 参考实现是 `httpx.get(..., trust_env=False)`（`_probe_ollama`）——
			// **必须忽略宿主代理**，否则本机探测全失败。
			f.record(pyjson.F("httpx_get", []any{url, timeout, false}))
			if f.httpxRaise {
				return 0, ""
			}
			return f.httpxStatus, f.httpxText
		},
		Prober: func(baseURL string) (int, string) {
			f.record(pyjson.F("prober", baseURL))
			if f.httpxRaise {
				return 0, ""
			}
			return f.httpxStatus, f.httpxText
		},
		FS:       f,
		Environ:  func() map[string]string { return f.environ },
		Platform: func() string { return f.platform },
		ProbeContainers: func(run selfcheck.SimpleRunFunc) *containerenv.Env {
			f.record(pyjson.F("container_probe", true))
			return f.cenv
		},
		LaunchDesktop: func(env *containerenv.Env, run selfcheck.SimpleRunFunc) (bool, string) {
			path := ""
			if env != nil {
				path = env.DesktopPath
			}
			f.record(pyjson.F("launch_desktop", true), pyjson.F("desktop_path", path))
			return f.launchStarted, f.launchWhy
		},
		ProbeCompose: func(run selfcheck.SimpleRunFunc) (compose.Probe, error) {
			f.record(pyjson.F("probe_compose", true))
			return f.composeProbe, nil
		},
		ComposeReason: func() string { f.record(pyjson.F("compose_reason", true)); return f.composeReason },
		LoadYAML:      pyyaml.SafeLoad,
		DetectLocalKind: func(root string) string {
			f.record(pyjson.F("detect_local_kind", root))
			return f.kind
		},
		GetSpec: func(key string) (*toolchain.Spec, error) {
			f.record(pyjson.F("get_spec", key))
			return f.specs[key], nil
		},
		SupportedVersions: func(spec *toolchain.Spec) []string {
			f.record(pyjson.F("supported_versions", true))
			return append([]string{}, f.supportedVersions...)
		},
		JavaPlan: func(root string, config map[string]any) (*pyjson.Object, error) {
			f.record(pyjson.F("java_plan", true))
			if f.javaPlanRaise != "" {
				return nil, errors.New(f.javaPlanRaise)
			}
			if f.javaPlan == nil {
				return pyjson.NewObjectFrom(), nil
			}
			return f.javaPlan, nil
		},
		ResolveTool: func(key string, root string, config map[string]any) (*toolchain.Plan, error) {
			f.record(pyjson.F("resolve", key))
			if f.resolveMissing[key] {
				return nil, nil
			}
			if plan, present := f.resolves[key]; present {
				return plan, nil
			}
			return &toolchain.Plan{Kind: "none"}, nil
		},
		PrepareContainerShim: func(spec *toolchain.Spec, config map[string]any) error {
			key := ""
			if spec != nil {
				key = spec.Key
			}
			f.record(pyjson.F("prepare_container_shim", key))
			if f.shimRaise {
				return errors.New("shim 写不进去")
			}
			return nil
		},
		InstallTool: func(spec *toolchain.Spec, config map[string]any, version string,
			progress func(string)) (string, error) {
			key := ""
			if spec != nil {
				key = spec.Key
			}
			f.record(pyjson.F("install", pyjson.NewObjectFrom(
				pyjson.F("key", key), pyjson.F("version", version))))
			if f.installOK {
				return f.installDest, nil
			}
			return "", errors.New(f.installErr)
		},
		GateEnv: func(string) string { return "1" },
	}
}

// ── 假子进程 ────────────────────────────────────────────────────────────────

func (f *scFake) proc(argv []string, timeoutSeconds int, env map[string]string,
	stream bool) (*selfcheck.ProcResult, error) {
	key := strings.Join(argv, " ")
	var envValue any
	if env != nil {
		table := map[string]any{}
		for name, value := range env {
			table[name] = value
		}
		envValue = table
	}
	f.record(pyjson.F("run", stringsToAny(argv)), pyjson.F("timeout", timeoutSeconds),
		pyjson.F("env", envValue), pyjson.F("stream", stream))
	switch f.runRaise[key] {
	case "timeout":
		return nil, &selfcheck.ProcError{Kind: "timeout", Text: "命令超时"}
	case "notfound":
		return nil, &selfcheck.ProcError{Kind: "notfound", Text: "not found"}
	case "oserror":
		return nil, &selfcheck.ProcError{Kind: "oserror", Text: "[Errno 13] Permission denied"}
	}
	spec, present := f.runs[key]
	if seq, hasSeq := f.runSeq[key]; hasSeq {
		index := f.runSeen[key]
		f.runSeen[key] = index + 1
		if index >= len(seq) {
			index = len(seq) - 1
		}
		spec, present = seq[index], true
	}
	if !present {
		return &selfcheck.ProcResult{}, nil
	}
	return &selfcheck.ProcResult{Code: spec.code, Stdout: []byte(spec.stdout),
		Stderr: []byte(spec.stderr)}, nil
}

// ── 假文件系统 ──────────────────────────────────────────────────────────────

func (f *scFake) IsFile(path string) bool {
	f.record(pyjson.F("is_file", path))
	_, present := f.files[path]
	return present
}

func (f *scFake) Exists(path string) bool {
	f.record(pyjson.F("exists", path))
	if _, present := f.files[path]; present {
		return true
	}
	return f.dirs[path]
}

func (f *scFake) ReadText(path string) (string, error) {
	f.record(pyjson.F("read_text", path))
	if f.unreadable[path] {
		return "", errors.New("OSError: No such file or directory")
	}
	text, present := f.files[path]
	if !present {
		return "", errors.New("OSError: No such file or directory")
	}
	return text, nil
}

func (f *scFake) ReadBytes(path string) ([]byte, error) {
	f.record(pyjson.F("read_bytes", path))
	if f.unreadable[path] {
		return nil, errors.New("OSError: No such file or directory")
	}
	text, present := f.files[path]
	if !present {
		return nil, errors.New("OSError: No such file or directory")
	}
	return []byte(text), nil
}

func (f *scFake) WriteText(path string, text string) error {
	f.record(pyjson.F("write_text", []any{path, text}))
	if f.unwritable[path] {
		return errors.New("OSError: Permission denied")
	}
	f.files[path] = text
	return nil
}

func (f *scFake) WriteBytes(path string, data []byte) error {
	f.record(pyjson.F("write_bytes", []any{path, string(data)}))
	if f.unwritable[path] {
		return errors.New("OSError: Permission denied")
	}
	f.files[path] = string(data)
	return nil
}

func (f *scFake) GlobSH(root string) []string {
	f.record(pyjson.F("rglob", []any{root, "*.sh"}))
	return append([]string{}, f.glob[root]...)
}

// ── `<LIVE_HOME>` 占位符与掩码（§10.4 第 124 条）────────────────────────────

const selfcheckLiveHome = "/home/tester"

func liveHomeReplace(cases *pyjson.Object) *pyjson.Object {
	replaced := replaceSCValue(cases, "<LIVE_HOME>", "<HOME>")
	obj, _ := replaced.(*pyjson.Object)
	return obj
}

func replaceSCValue(value any, needle string, replacement string) any {
	switch typed := value.(type) {
	case string:
		return strings.ReplaceAll(typed, needle, replacement)
	case *pyjson.Object:
		out := pyjson.NewObjectFrom()
		for _, field := range typed.Fields() {
			out.Set(field.Key, replaceSCValue(field.Value, needle, replacement))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceSCValue(item, needle, replacement))
		}
		return out
	default:
		return value
	}
}

func maskSC(value any) any {
	switch typed := value.(type) {
	case *pyjson.Object:
		out := pyjson.NewObjectFrom()
		for _, field := range typed.Fields() {
			out.Set(field.Key, maskSC(field.Value))
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, maskSC(item))
		}
		return out
	case string:
		return strings.ReplaceAll(typed, selfcheckLiveHome, "<HOME>")
	default:
		return value
	}
}

// ── 取値助手 ────────────────────────────────────────────────────────────────

func scStrOr(c *pyjson.Object, key string, fallback string) string {
	if c == nil || !golden.Has(c, key) {
		return fallback
	}
	value := golden.Str(c, key)
	if value == "" {
		return fallback
	}
	return value
}

func scBoolOr(c *pyjson.Object, key string, fallback bool) bool {
	if c == nil || !golden.Has(c, key) || golden.Value(c, key) == nil {
		return fallback
	}
	return golden.Bool(c, key)
}

func scFloatOr(c *pyjson.Object, key string, fallback float64) float64 {
	if c == nil || !golden.Has(c, key) || golden.Value(c, key) == nil {
		return fallback
	}
	value := golden.Value(c, key)
	switch typed := value.(type) {
	case json.Number:
		// `pyjson.Decode` 为保精度把数字一律解成 `json.Number`（§10.4 第 3 条）。
		if number, err := typed.Float64(); err == nil {
			return number
		}
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	}
	return fallback
}

// scIntOr 是"用例没写就用参考实现的默认值"（Go 没有关键字默认值，测试这一侧补上）。
func scIntOr(c *pyjson.Object, key string, fallback int64) int64 {
	if c == nil || !golden.Has(c, key) || golden.Value(c, key) == nil {
		return fallback
	}
	return golden.Int(c, key)
}

func scInts(items []int) []any {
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

func scStrList(obj *pyjson.Object, key string) []string {
	if obj == nil {
		return nil
	}
	items := golden.Arr(obj, key)
	out := make([]string, 0, len(items))
	for _, raw := range items {
		out = append(out, asString(raw))
	}
	return out
}

func scEnvOf(c *pyjson.Object) map[string]string {
	table := golden.Obj(golden.Value(c, "env"))
	if table == nil {
		return nil
	}
	out := map[string]string{}
	for _, field := range table.Fields() {
		out[field.Key] = asString(field.Value)
	}
	return out
}

func asString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case float64:
		return pyjson.FormatFloat(typed)
	case json.Number:
		return typed.String()
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		text, _ := pyjson.Serialize(typed)
		return text
	}
}

func asInt(value any) int64 {
	switch typed := value.(type) {
	case json.Number:
		if number, err := typed.Int64(); err == nil {
			return number
		}
		if number, err := typed.Float64(); err == nil {
			return int64(number)
		}
	case float64:
		return int64(typed)
	case int:
		return int64(typed)
	case int64:
		return typed
	case string:
		number, err := strconv.ParseInt(typed, 10, 64)
		if err != nil {
			return 0
		}
		return number
	}
	return 0
}

func scObjectToMap(obj *pyjson.Object) map[string]any {
	if obj == nil {
		return nil
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}

func scChecks(checks []selfcheck.Check) []any {
	out := make([]any, 0, len(checks))
	for _, check := range checks {
		out = append(out, check.ToObject())
	}
	return out
}
