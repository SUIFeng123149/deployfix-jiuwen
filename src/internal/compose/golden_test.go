package compose_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// compose 命令解析面（`services/compose.py`）金标重放（P2 第十八块）。
//
// 这一层冻的是"该用哪条 compose 命令"的**全部可观察语义**：候选顺序（docker compose 插件 →
// standalone → podman → nerdctl）、`which` 落空就不跑命令、每条候选的两条探测写法
// （`version --short` → `version`，nerdctl 只有 `--help`）、版本串正则、TTL 缓存
// （命中 / 过期重探 / `invalidate_cache` / 注入替身不写缓存）、`to_dict()` 的键序与
// `ok` 属性、`with_file`。
//
// **注入面**（与 regen 侧一一对应）：假 `Which`、假 `Run`（argv + 整数秒超时逐字进 `calls`）、
// 假 `Now`（TTL 判据）。**一次真子进程都没有** —— 生产的 `Run` 原语自己挂
// `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 闸门，那一条由 `assembly_test.go` 的哨兵单测单独钉。
func TestGoldenCompose(t *testing.T) {
	cases, expected, err := golden.Load("compose")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("compose")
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
		compose.InvalidateCache() // 参考侧每个用例开跑前也清缓存（模块级状态）
		got := runComposeCase(t, c)
		if diff, overridden := allowed[id]; overridden {
			if diff.GoResult == "error" && !isErrorResult(got) {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错：%s", id,
					shorten(diff.Reason, 40), pyjson.CanonicalString(got))
			}
			continue
		}
		if gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want); gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, shorten(wantCanon, 700), shorten(gotCanon, 700))
		}
	}
	if seen != 25 {
		t.Errorf("金标里共有 25 条用例，实际遍历到 %d 条", seen)
	}
}

// TestComposeConstants 常量表也是契约：默认命令 / TTL / 候选表（说明 + 命令前缀，**保序**）。
func TestComposeConstants(t *testing.T) {
	_, expected, err := golden.Load("compose")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	want := golden.Obj(golden.Value(expected, "constants"))
	if want == nil {
		t.Fatal("金标里没有 constants")
	}
	got := compose.Constants()
	for _, field := range want.Fields() {
		value, _ := got.Get(field.Key)
		if pyjson.CanonicalString(value) != pyjson.CanonicalString(field.Value) {
			t.Errorf("常量 %s 与参考实现不一致\n  参考: %s\n  Go  : %s", field.Key,
				pyjson.CanonicalString(field.Value), pyjson.CanonicalString(value))
		}
	}
	if len(got.Fields()) != len(want.Fields()) {
		t.Errorf("常量表的键数不一致：got %d want %d", len(got.Fields()), len(want.Fields()))
	}
}

// ── 逐条用例分发（与 regen 的 `dispatch` 一一对应）──────────────────────────

func runComposeCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fake := newComposeFake(c)
	deps := compose.Deps{Which: fake.which, Run: fake.run, Now: fake.now,
		GateEnv: func(string) string { return "" }}
	result := dispatchCompose(t, deps, fake, c)
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", anyObjects(fake.calls)),
	)
}

func dispatchCompose(t *testing.T, deps compose.Deps, fake *composeFake, c *pyjson.Object) any {
	t.Helper()
	switch fn := golden.Str(c, "fn"); fn {
	case "probe_compose":
		probe, err := deps.ProbeCompose(probeOptions(t, c, fake))
		if err != nil {
			t.Fatalf("注入的替身不该报错：%v", err)
		}
		return probeResult(probe)
	case "resolve_compose":
		return anyStrings(deps.ResolveCompose(nil))
	case "compose_reason":
		return compose.CachedReason()
	case "with_file":
		return anyStrings(compose.WithFile(golden.StrList(c, "base"), golden.Str(c, "compose_file")))
	case "parse_version":
		return compose.ParseVersion(golden.Str(c, "output"))
	case "candidates":
		return compose.VerbatimCandidates()
	case "cache_scenario":
		return cacheScenario(t, deps, fake, c)
	}
	t.Fatalf("未知 fn：%s", golden.Str(c, "fn"))
	return nil
}

// cacheScenario 复刻 regen 的 `_cache_scenario`：一串操作（resolve / probe / reason /
// advance / invalidate）→ 每步的结果（`advance` 与 `invalidate` 给 `null`）。
func cacheScenario(t *testing.T, deps compose.Deps, fake *composeFake, c *pyjson.Object) any {
	t.Helper()
	out := []any{}
	for _, raw := range golden.Arr(c, "steps") {
		step := golden.Obj(raw)
		switch op := golden.Str(step, "op"); op {
		case "resolve":
			out = append(out, anyStrings(deps.ResolveCompose(nil)))
		case "probe":
			probe, err := deps.ProbeCompose(probeOptions(t, step, fake))
			if err != nil {
				t.Fatalf("注入的替身不该报错：%v", err)
			}
			out = append(out, probeResult(probe))
		case "reason":
			out = append(out, compose.CachedReason())
		case "invalidate":
			compose.InvalidateCache()
			out = append(out, nil)
		case "advance":
			fake.clock += float64(golden.Int(step, "seconds"))
			out = append(out, nil)
		default:
			t.Fatalf("未知 step：%s", op)
		}
	}
	return out
}

// probeOptions 复刻 regen 的 `_probe_kwargs`。
func probeOptions(t *testing.T, c *pyjson.Object, fake *composeFake) compose.ProbeOptions {
	t.Helper()
	timeout := golden.Int(c, "timeout")
	if timeout == 0 {
		timeout = 20
	}
	opts := compose.ProbeOptions{Timeout: time.Duration(timeout) * time.Second,
		UseCache: golden.Bool(c, "use_cache")}
	if golden.Bool(c, "use_runner_param") {
		opts.Runner = fake.run
	}
	return opts
}

// probeResult 与 regen 的 `_probe_result` 同形：`{probe, keys, ok}`（`keys` 钉住 dict 的键序）。
func probeResult(probe compose.Probe) *pyjson.Object {
	dict := probe.ToDict()
	keys := []any{}
	for _, field := range dict.Fields() {
		keys = append(keys, field.Key)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("probe", dict),
		pyjson.F("keys", keys),
		pyjson.F("ok", probe.OK()),
	)
}

// ── 假件（与 regen 的假 shutil.which / 假 proc.run_text / 假 time.monotonic 一一对应）──

type runSpec struct {
	code   int
	output string
}

type composeFake struct {
	whichTable map[string]string
	runs       map[string]runSpec
	raises     map[string]string
	fallback   *runSpec
	clock      float64
	calls      []*pyjson.Object
}

func newComposeFake(c *pyjson.Object) *composeFake {
	fake := &composeFake{whichTable: map[string]string{}, runs: map[string]runSpec{},
		raises: map[string]string{}, clock: 1000}
	if table := golden.Obj(golden.Value(c, "which")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.whichTable[field.Key] = text
		}
	}
	if table := golden.Obj(golden.Value(c, "run")); table != nil {
		for _, field := range table.Fields() {
			spec := golden.Obj(field.Value)
			fake.runs[field.Key] = runSpec{code: int(golden.Int(spec, "rc")),
				output: golden.Str(spec, "out")}
		}
	}
	if table := golden.Obj(golden.Value(c, "run_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.raises[field.Key] = text
		}
	}
	if spec := golden.Obj(golden.Value(c, "run_default")); spec != nil {
		fake.fallback = &runSpec{code: int(golden.Int(spec, "rc")), output: golden.Str(spec, "out")}
	}
	return fake
}

func (f *composeFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

// which 与 regen 的假 `shutil.which` 一样：**每问一次记一笔**。
func (f *composeFake) which(name string) string {
	f.record(pyjson.F("which", name))
	return f.whichTable[name]
}

// run 与 regen 的假 `proc.run_text` / 假 `runner` 同形：argv 与**整数秒**超时进 calls，
// 声明的异常分支回 error（参考侧那边 `_run` 会把它折成 `(-1, "")`）。
func (f *composeFake) run(argv []string, timeout time.Duration) (int, string, error) {
	key := strings.Join(argv, " ")
	f.record(pyjson.F("run", anyStrings(argv)), pyjson.F("timeout", compose.FormatTimeout(timeout)))
	switch f.raises[key] {
	case "timeout":
		return -1, "", fmt.Errorf("context deadline exceeded（假件：%s）", key)
	case "oserror":
		return -1, "", fmt.Errorf("runner 起不来（假件：%s）", key)
	}
	if spec, ok := f.runs[key]; ok {
		return spec.code, spec.output, nil
	}
	if f.fallback != nil {
		return f.fallback.code, f.fallback.output, nil
	}
	return 1, "", nil
}

func (f *composeFake) now() float64 { return f.clock }

func anyObjects(items []*pyjson.Object) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func anyStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func isErrorResult(value any) bool {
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

func shorten(text string, limit int) string {
	if len([]rune(text)) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}
