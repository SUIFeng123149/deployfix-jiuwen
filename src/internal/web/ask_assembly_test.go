package web_test

// 装配守卫（P3 第十一块后半）：`/api/ask` 那条链**最危险的错误不是"某条分支算错"**，
// 而是**装配悄悄缺一块** —— 缺 `RegisterDeployed` 用户确认部署后「我的项目」静默少一条、
// 缺 `ProbePortInUse` 确认卡永远说"端口没被占用"、缺 `ReuseInspect` 复用事实全丢。
//
// 判据分三类（与其它包同一套）：
//  1. **逐项非 nil** + 与 `AskInjectionPointCount()` 对账（少一条 = 清单漏了一个）；
//  2. **逐项 drop → `Require()` 必须 panic 且点名那一个**（**直接置 nil 再判**，
//     不许过 `any` 中转 —— §10.4 第 69 / 80 条）。
//  3. **成功响应的键序**（`*pyjson.Object` 保序：`writeJSONOrdered` 打出来的就是它）。

import (
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/web"
)

// askWiredDeps 造一份**每一项都接上**的 `AskDeps`（复用金标重放的假件装置 ——
// 它们本身就是"注入的假件"，不是静默成功的桩）。
func askWiredDeps(t *testing.T) web.AskDeps {
	t.Helper()
	fixture := newAskFixture(t, pyjson.NewObject(), &rec{})
	return fixture.deps(t)
}

// TestAskDepsWiresEveryInjectionPoint 逐项非 nil + 与包自报的条数对账。
func TestAskDepsWiresEveryInjectionPoint(t *testing.T) {
	deps := askWiredDeps(t)
	// ⚠ 这张表**只列可 nil 的 Kind**（`func` / interface / `map` / `slice` / `chan` / `ptr`）。
	// `Home` 是 `string` —— **不可能为 nil**，装进 `any` 之后 `== nil` 恒假（§10.4 第 69 条），
	// 所以它**不在**这张表里：它的"缺"是**空串**，单独用零值判据（见下；drops 那圈也是
	// `d.Home = ""`，两处口径一致）。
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
	// `Home` 的零值判据（空串 = 缺）。
	// 顺带钉住"它的类型没有被改成可 nil 的" —— 类型一变，这行就该删、上面那张表就该多一行。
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

// TestAskRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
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

// TestAskResponseKeepsKeyOrder 成功响应的**键序**是契约（`*pyjson.Object` + `writeJSONOrdered`）：
// 金标 `body_text` 逐字节冻了 29 条，这里再钉一条"第一屏"的键序（改了赋值顺序当场红）。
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
