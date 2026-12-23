package k8senv_test

import (
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/pyjson"
)

// `k8s_env.py`（135 行）金标重放（P2 第二十一块）。
//
// 冻的是 `env_plan` 工具在 k8s/helm 形态下给用户的**完整建议命令序列**
// （kind 安装 / 写配置 / 建群 / 等节点 Ready）与 `kind_config_yaml` 的**逐字节文本** ——
// 用户会把它复制出去执行，差一个空格都算契约。
//
// **注入面**：假 `Which` / 假 `Run`（argv + 整数秒超时逐字进 `calls`）。
// **一次真子进程都没有** —— 生产 `Run` 自己挂闸门，由 `assembly_test.go` 的哨兵单测单独钉。
func TestGoldenK8sEnv(t *testing.T) {
	cases, expected, err := golden.Load("k8s_env")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("k8s_env")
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
		fake := newEnvFake(c)
		got := runEnvCase(t, fake, c)
		if _, overridden := allowed[id]; overridden {
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, shortenEnv(wantCanon, 1200),
				shortenEnv(gotCanon, 1200))
		}
	}
	if seen != 25 {
		t.Errorf("金标里共有 25 条用例，实际遍历到 %d 条", seen)
	}
}

// TestK8sEnvConstants 常量表也是契约（缺省加速源 / kind→节点镜像映射 / 缺省 kind 版本）。
func TestK8sEnvConstants(t *testing.T) {
	_, expected, err := golden.Load("k8s_env")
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
	got := k8senvConstants()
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

func k8senvConstants() map[string]any {
	tags := pyjson.NewObjectFrom()
	for _, key := range sortedTagKeys() {
		tags.Set(key, k8senv.KindNodeTags[key])
	}
	return map[string]any{
		"default_mirrors":      envStrings(k8senv.DefaultMirrors),
		"kind_node_tags":       tags,
		"default_kind_version": k8senv.DefaultKindVersion,
	}
}

func sortedTagKeys() []string {
	keys := []string{}
	for key := range k8senv.KindNodeTags {
		keys = append(keys, key)
	}
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	return keys
}

// ── 逐条用例分发（与 regen 的 `DISPATCH` 一一对应）──────────────────────────

func runEnvCase(t *testing.T, fake *envFake, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "node_tag":
		kind := ""
		if value := golden.Value(c, "kind"); value != nil {
			kind, _ = value.(string)
		}
		result = pyjson.NewObjectFrom(pyjson.F("tag", k8senv.NodeTagFor(kind)))
	case "kind_config":
		var mirrors []string
		if golden.Has(c, "mirrors") {
			mirrors = []string{}
			for _, raw := range golden.Arr(c, "mirrors") {
				if text, ok := raw.(string); ok {
					mirrors = append(mirrors, text)
				}
			}
		}
		nodeImage := ""
		if value := golden.Value(c, "node_image"); value != nil {
			nodeImage, _ = value.(string)
		}
		result = pyjson.NewObjectFrom(pyjson.F("yaml", k8senv.KindConfigYAML(mirrors, nodeImage)))
	case "cluster_plan":
		config := map[string]any{}
		if table := golden.Obj(golden.Value(c, "config")); table != nil {
			for _, field := range table.Fields() {
				config[field.Key] = field.Value
			}
		}
		plan, err := k8senv.ClusterPlan(fake.deps(), config)
		if err != nil {
			t.Fatalf("cluster_plan 出错：%v", err)
		}
		result = plan.ToDict()
	case "constants":
		result = k8senvConstantsObject()
	default:
		t.Fatalf("未知 fn：%s", fn)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", fake.callsAny()),
	)
}

func k8senvConstantsObject() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("default_mirrors", envStrings(k8senv.DefaultMirrors)),
		pyjson.F("kind_node_tags", func() *pyjson.Object {
			out := pyjson.NewObjectFrom()
			for _, key := range sortedTagKeys() {
				out.Set(key, k8senv.KindNodeTags[key])
			}
			return out
		}()),
		pyjson.F("default_kind_version", k8senv.DefaultKindVersion),
	)
}

func envStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func shortenEnv(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// ── 假件 ────────────────────────────────────────────────────────────────────

type envFake struct {
	which    map[string]string
	runs     map[string]envRun
	runRaise map[string]string
	calls    []*pyjson.Object
}

type envRun struct {
	code   int
	stdout string
	stderr string
}

func newEnvFake(c *pyjson.Object) *envFake {
	f := &envFake{which: map[string]string{}, runs: map[string]envRun{}, runRaise: map[string]string{}}
	if table := golden.Obj(golden.Value(c, "which")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			if text != "" {
				f.which[field.Key] = text
			}
		}
	}
	if table := golden.Obj(golden.Value(c, "run")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			f.runs[field.Key] = envRun{code: int(golden.Int(row, "rc")),
				stdout: golden.Str(row, "stdout"), stderr: golden.Str(row, "stderr")}
		}
	}
	if table := golden.Obj(golden.Value(c, "run_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			f.runRaise[field.Key] = text
		}
	}
	return f
}

func (f *envFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *envFake) callsAny() []any {
	out := make([]any, 0, len(f.calls))
	for _, item := range f.calls {
		out = append(out, item)
	}
	return out
}

func (f *envFake) deps() k8senv.Deps {
	return k8senv.Deps{
		Which: func(name string) string {
			f.record(pyjson.F("which", name))
			return f.which[name]
		},
		Run: func(argv []string, timeoutSeconds int) (*k8senv.RunResult, error) {
			// 参考实现的 `_capture` 固定 `capture_output=True, text=True, errors="replace", check=False`。
			f.record(pyjson.F("run", envStrings(argv)), pyjson.F("timeout", timeoutSeconds),
				pyjson.F("text", true), pyjson.F("check", false))
			key := strings.Join(argv, " ")
			if kind, present := f.runRaise[key]; present {
				if kind == "timeout" {
					return nil, fmt.Errorf("TimeoutExpired: %s", key)
				}
				return nil, fmt.Errorf("OSError: %s", key)
			}
			spec, present := f.runs[key]
			if !present {
				return &k8senv.RunResult{Code: 0}, nil
			}
			return &k8senv.RunResult{Code: spec.code, Output: spec.stdout + spec.stderr}, nil
		},
		GateEnv: func(string) string { return "" },
	}
}
