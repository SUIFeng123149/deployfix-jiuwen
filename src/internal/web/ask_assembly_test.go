package web_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/web"
)

func askWiredDeps(t *testing.T) web.AskDeps {
	t.Helper()
	fixture := newAskFixture(t, pyjson.NewObject(), &rec{})
	return fixture.deps(t)
}

func TestAskDepsWiresEveryInjectionPoint(t *testing.T) {
	deps := askWiredDeps(t)
	checks := []struct {
		name  string
		value any
	}{
		{"LoadConfig", deps.LoadConfig},
		{"Cwd", deps.Cwd},
		{"Path", deps.Path},
		{"ClassifyIntent", deps.ClassifyIntent},
		{"Templates", deps.Templates},
		{"DefaultWorkspace", deps.DefaultWorkspace},
		{"GenerateProject", deps.GenerateProject},
		{"ReadMeta", deps.ReadMeta},
		{"PrepareProject", deps.PrepareProject},
		{"CollectEnv", deps.CollectEnv},
		{"SelfcheckPayload", deps.SelfcheckPayload},
		{"SpawnSession", deps.SpawnSession},
		{"NormalizeOptions", deps.NormalizeOptions},
		{"EnsureDir", deps.EnsureDir},
		{"ProbePortInUse", deps.ProbePortInUse},
		{"DetectPort", deps.DetectPort},
		{"DetectDeployMethod", deps.DetectDeployMethod},
		{"PortConflictReport", deps.PortConflictReport},
		{"SameOrigin", deps.SameOrigin},
		{"RemoteOf", deps.RemoteOf},
		{"ContainerEnvProbe", deps.ContainerEnvProbe},
		{"LoadDeployed", deps.LoadDeployed},
		{"ReuseInspect", deps.ReuseInspect},
		{"RegisterDeployed", deps.RegisterDeployed},
	}
	// "别悄悄少一个"这条不变：nil 判据 24 个 + 零值判据 1 个（Home）= `AskInjectionPointCount`。
	if len(checks)+1 != web.AskInjectionPointCount {
		t.Fatalf("注入点个数变了：单测列了 %d 个（%d 个 nil 判据 + 1 个零值判据 Home）、包自报 %d 个",
			len(checks)+1, len(checks), web.AskInjectionPointCount)
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("装配漏了注入点：%s", check.name)
		}
	}
	if assemblyguard.Nilable(deps.Home) {
		t.Error("Home 竟然成了可 nil 的类型 —— 判据与字段类型脱节了（上面那张表该多一行）")
	}
	if deps.Home == "" {
		t.Error("装配漏了注入点：Home（空串 = 缺）")
	}
	// 生产装配也要能过 `Require()`（不然装配层一跑就 panic）。
	if _, err := web.Ask(deps, pyjson.NewObjectFrom(pyjson.F("text", "   "))); err == nil {
		t.Error("空 text 应当 400（响应为 nil 错误 = 分支没接上）")
	}
}

func TestAskRequireNamesEveryMissingPoint(t *testing.T) {
	base := askWiredDeps(t)
	drops := []struct {
		name string
		drop func(d *web.AskDeps)
	}{
		{"Home", func(d *web.AskDeps) { d.Home = "" }},
		{"LoadConfig", func(d *web.AskDeps) { d.LoadConfig = nil }},
		{"Cwd", func(d *web.AskDeps) { d.Cwd = nil }},
		{"Path", func(d *web.AskDeps) { d.Path = nil }},
		{"ClassifyIntent", func(d *web.AskDeps) { d.ClassifyIntent = nil }},
		{"Templates", func(d *web.AskDeps) { d.Templates = nil }},
		{"DefaultWorkspace", func(d *web.AskDeps) { d.DefaultWorkspace = nil }},
		{"GenerateProject", func(d *web.AskDeps) { d.GenerateProject = nil }},
		{"ReadMeta", func(d *web.AskDeps) { d.ReadMeta = nil }},
		{"PrepareProject", func(d *web.AskDeps) { d.PrepareProject = nil }},
		{"CollectEnv", func(d *web.AskDeps) { d.CollectEnv = nil }},
		{"SelfcheckPayload", func(d *web.AskDeps) { d.SelfcheckPayload = nil }},
		{"SpawnSession", func(d *web.AskDeps) { d.SpawnSession = nil }},
		{"NormalizeOptions", func(d *web.AskDeps) { d.NormalizeOptions = nil }},
		{"EnsureDir", func(d *web.AskDeps) { d.EnsureDir = nil }},
		{"ProbePortInUse", func(d *web.AskDeps) { d.ProbePortInUse = nil }},
		{"DetectPort", func(d *web.AskDeps) { d.DetectPort = nil }},
		{"DetectDeployMethod", func(d *web.AskDeps) { d.DetectDeployMethod = nil }},
		{"PortConflictReport", func(d *web.AskDeps) { d.PortConflictReport = nil }},
		{"SameOrigin", func(d *web.AskDeps) { d.SameOrigin = nil }},
		{"RemoteOf", func(d *web.AskDeps) { d.RemoteOf = nil }},
		{"ContainerEnvProbe", func(d *web.AskDeps) { d.ContainerEnvProbe = nil }},
		{"LoadDeployed", func(d *web.AskDeps) { d.LoadDeployed = nil }},
		{"ReuseInspect", func(d *web.AskDeps) { d.ReuseInspect = nil }},
		{"RegisterDeployed", func(d *web.AskDeps) { d.RegisterDeployed = nil }},
	}
	if len(drops) != web.AskInjectionPointCount {
		t.Fatalf("逐项 drop 的条数（%d）与 AskInjectionPointCount（%d）不一致",
			len(drops), web.AskInjectionPointCount)
	}
	for _, row := range drops {
		func() {
			broken := base
			row.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", row.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, row.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", row.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

func TestAskResponseKeepsKeyOrder(t *testing.T) {
	cases, _, err := golden.Load("ask")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceAskHome(cases)
	raw := golden.Find(golden.Arr(cases, "cases"), "id", "no_target_deploy")
	if raw == nil {
		t.Fatal("金标里没有 no_target_deploy 用例")
	}
	fixture := newAskFixture(t, raw, &rec{})
	payload, err := web.Ask(fixture.deps(t), golden.Obj(golden.Value(raw, "body")))
	if err != nil {
		t.Fatalf("这一条不该报错：%v", err)
	}
	want := []string{"intent", "label", "confidence", "note", "degraded", "degrade_reason",
		"deploy_mode", "container_env_warning", "path_problem", "location", "scaffolded",
		"session_id", "mission", "message", "needs_input", "kind", "questions", "warnings",
		"deploy_options", "source_kind", "remote"}
	fields := payload.Fields()
	if len(fields) != len(want) {
		t.Fatalf("键个数变了：%d（期望 %d）—— 键：%s", len(fields), len(want), keysOfAsk(payload))
	}
	for index, field := range fields {
		if field.Key != want[index] {
			t.Errorf("第 %d 个键是 %q（期望 %q）—— 键序是响应体字节的一部分",
				index, field.Key, want[index])
		}
	}
}

func keysOfAsk(object *pyjson.Object) string {
	keys := make([]string, 0, object.Len())
	for _, field := range object.Fields() {
		keys = append(keys, field.Key)
	}
	return strings.Join(keys, ", ")
}
