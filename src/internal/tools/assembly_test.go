package tools_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/tools"
)

// 生产装配的**守卫单测**（照 `internal/intake` / `internal/sandbox` / `internal/compose` 的模式）：
//
//	① 逐项非 nil —— 少一个注入点就是静默的假结论；
//	② 逐项 drop → `Require()` 必须点它的名 panic（**值类型装箱进 `any` 后 ≠ nil** 那条坑：
//	   所以 `Require()` 里每一项都写 `== nil`，这里的"逐项 drop"就是证明）；
//	③ **落痕哨兵**：闸门关着时 `ExternalCalls()==0` / `NetworkCalls()==0` ——
//	   这是"闸门被绕开"的唯一观测点（§10.4 第 55/105 条）；
//	④ 闸门**开着**时走真原语（这里用注入的假件证明"闸门不是写死的"）；
//	⑤ 五处子进程闸门常量**逐字节相等**（§10.4 第 119 条）。

func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := tools.System(tools.SystemOptions{GateEnv: emptyEnv})
	// **逐项写 `== nil`**（不许装进 `any` 再判空 —— 值类型装箱进 `any` 之后永远不等于 nil，
	// docs §10.4 第 69 条）。
	missing := []string{}
	if deps.FS == nil {
		missing = append(missing, "FS")
	}
	if deps.ExpandUser == nil {
		missing = append(missing, "ExpandUser")
	}
	if deps.Platform == nil {
		missing = append(missing, "Platform")
	}
	if deps.Runner == nil {
		missing = append(missing, "Runner")
	}
	if deps.RunText == nil {
		missing = append(missing, "RunText")
	}
	if deps.BgLauncher == nil {
		missing = append(missing, "BgLauncher")
	}
	if deps.HTTP == nil {
		missing = append(missing, "HTTP")
	}
	if deps.Env == nil {
		missing = append(missing, "Env")
	}
	if deps.Compose == nil {
		missing = append(missing, "Compose")
	}
	if deps.Toolchain == nil {
		missing = append(missing, "Toolchain")
	}
	if deps.Now == nil {
		missing = append(missing, "Now")
	}
	if deps.UUID == nil {
		missing = append(missing, "UUID")
	}
	if deps.GateEnv == nil {
		missing = append(missing, "GateEnv")
	}
	if deps.Verify == nil {
		missing = append(missing, "Verify")
	}
	if deps.ClusterPlan == nil {
		missing = append(missing, "ClusterPlan")
	}
	if deps.ResolveTool == nil {
		missing = append(missing, "ResolveTool")
	}
	if deps.GetKB == nil {
		missing = append(missing, "GetKB")
	}
	if deps.ProjectIssues == nil {
		missing = append(missing, "ProjectIssues")
	}
	if len(missing) > 0 {
		t.Errorf("生产装配漏了注入点：%s", strings.Join(missing, "、"))
	}
	if tools.InjectionPointCount() != 18 {
		t.Errorf("注入点个数变了（现在 %d 个）：装配守卫要跟着改", tools.InjectionPointCount())
	}
}

func TestSystemRequiresEveryInjectionPoint(t *testing.T) {
	// 逐项 drop：把某一项设成 nil，`Require()` 必须 panic 并且**点它的名**。
	drops := []struct {
		name string
		drop func(*tools.Deps)
	}{
		{"FS", func(d *tools.Deps) { d.FS = nil }},
		{"ExpandUser", func(d *tools.Deps) { d.ExpandUser = nil }},
		{"Platform", func(d *tools.Deps) { d.Platform = nil }},
		{"Runner", func(d *tools.Deps) { d.Runner = nil }},
		{"RunText", func(d *tools.Deps) { d.RunText = nil }},
		{"BgLauncher", func(d *tools.Deps) { d.BgLauncher = nil }},
		{"HTTP", func(d *tools.Deps) { d.HTTP = nil }},
		{"Env", func(d *tools.Deps) { d.Env = nil }},
		{"Compose", func(d *tools.Deps) { d.Compose = nil }},
		{"Toolchain", func(d *tools.Deps) { d.Toolchain = nil }},
		{"Now", func(d *tools.Deps) { d.Now = nil }},
		{"UUID", func(d *tools.Deps) { d.UUID = nil }},
		{"GateEnv", func(d *tools.Deps) { d.GateEnv = nil }},
		{"Verify", func(d *tools.Deps) { d.Verify = nil }},
		{"ClusterPlan", func(d *tools.Deps) { d.ClusterPlan = nil }},
		{"ResolveTool", func(d *tools.Deps) { d.ResolveTool = nil }},
		{"GetKB", func(d *tools.Deps) { d.GetKB = nil }},
		{"ProjectIssues", func(d *tools.Deps) { d.ProjectIssues = nil }},
	}
	for _, item := range drops {
		deps := tools.System(tools.SystemOptions{GateEnv: emptyEnv})
		item.drop(&deps)
		func() {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("缺 %s 时 Require() 没有 panic", item.name)
					return
				}
				if !strings.Contains(toString(recovered), item.name) {
					t.Errorf("缺 %s 时 panic 没点名：%v", item.name, recovered)
				}
			}()
			deps.Require()
		}()
	}
}

// TestGateClosedNeverStartsProcessOrConnects 闸门关着时：**一个进程都不起、一个字节都不出网**。
func TestGateClosedNeverStartsProcessOrConnects(t *testing.T) {
	deps := tools.System(tools.SystemOptions{GateEnv: emptyEnv})
	tools.ResetSentinels()
	root := t.TempDir()
	ctx := tools.NewToolContext(models.NewProjectProfile(root), models.NewEnvFingerprint(), root)

	// exec_command：进门之后在**生产原语**上被闸门挡住。
	result := tools.ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"echo", "hi"}),
		pyjson.F("justification", "j")), ctx)
	if result.OK {
		t.Errorf("闸门关着时 exec_command 不该成功：%s", result.Output)
	}
	if !strings.Contains(result.Output, "命令未执行（闸门未开："+tools.EnvAllowSubprocess+"=1）") {
		t.Errorf("闸门关着时的措辞不对（要如实说「未执行」，不许说「执行了但失败」）：%s", result.Output)
	}

	// logs_fetch（docker）：同一条路。
	logs := tools.LogsFetch(deps, pyjson.NewObjectFrom(pyjson.F("source", "docker")), ctx)
	if logs.OK {
		t.Errorf("闸门关着时 logs_fetch 不该成功：%s", logs.Output)
	}

	// http_probe：出网闸门。
	probe := tools.HTTPProbe(deps, pyjson.NewObjectFrom(
		pyjson.F("url", "http://127.0.0.1:1/x")), ctx)
	if probe.OK {
		t.Errorf("闸门关着时 http_probe 不该成功：%s", probe.Output)
	}
	if !strings.Contains(probe.Output, "HTTP 探测未发起（闸门未开："+tools.EnvAllowNetwork+"=1）") {
		t.Errorf("出网闸门关着时的措辞不对：%s", probe.Output)
	}

	if got := tools.ExternalCalls(); got != 0 {
		t.Errorf("闸门关着时生产子进程原语被碰了 %d 次（落痕哨兵该恒 0）", got)
	}
	if got := tools.NetworkCalls(); got != 0 {
		t.Errorf("闸门关着时生产出网原语被碰了 %d 次（落痕哨兵该恒 0）", got)
	}
}

// TestGateOpenUsesPrimitives 闸门**开着**时走的是注入的真原语（证明闸门不是写死的）：
// 这里注入假原语（真起进程会出网/写盘，验收纪律见 §10.4 第 55 条），断言"原语被调到了"。
func TestGateOpenUsesPrimitives(t *testing.T) {
	openEnv := func(name string) string { return "1" }
	deps := tools.Deps{
		FS:         fakeEmptyFS{},
		ExpandUser: func(path string) string { return path },
		Platform:   func() string { return "linux" },
		Runner: func(argv []string, cwd string, env map[string]string, timeout int,
			onLine func(string)) (*tools.RunResult, error) {
			return &tools.RunResult{Code: 0, Output: "ok\n"}, nil
		},
		RunText: func(argv []string, cwd string, timeout int) (*tools.RunResult, error) {
			return &tools.RunResult{Code: 0, Output: "logs\n"}, nil
		},
		BgLauncher: func(argv []string, cwd string, env map[string]string, logPath string) (int, error) {
			return 77, nil
		},
		HTTP: func(req tools.HTTPRequest) (*tools.HTTPResponse, error) {
			return &tools.HTTPResponse{Status: 200, Headers: [][2]string{{"A", "1"}},
				Body: []byte("hi")}, nil
		},
		Env:       func() map[string]string { return map[string]string{} },
		Compose:   func(config map[string]any) []string { return []string{"docker", "compose"} },
		Toolchain: func(config map[string]any) map[string]string { return map[string]string{} },
		Now:       func() int64 { return 1 },
		UUID:      func() string { return "abcdef" },
		GateEnv:   openEnv,
		Verify:    gateProbeEngine{},
		ClusterPlan: func(config map[string]any) (k8senv.Plan, error) {
			return k8senv.Plan{Kind: "/usr/local/bin/kind", Commands: []string{"kind create cluster"}}, nil
		},
		ResolveTool: func(key string, root *string, config map[string]any) (*toolchain.Plan, error) {
			return nil, nil
		},
		GetKB: func(config map[string]any) (tools.KBSearcher, error) {
			return nil, errors.New("这条用例不碰知识库")
		},
		ProjectIssues: func(repo string, rawError string, topK int) ([]*kb.Issue, error) {
			return nil, nil
		},
	}
	deps.Require()
	root := t.TempDir()
	ctx := tools.NewToolContext(models.NewProjectProfile(root), models.NewEnvFingerprint(), root)

	probe := tools.HTTPProbe(deps, pyjson.NewObjectFrom(pyjson.F("url", "http://h/x")), ctx)
	if !probe.OK {
		t.Fatalf("出网闸门开着时 http_probe 该成功：%s", probe.Output)
	}
	if !strings.Contains(probe.Output, "HTTP 200 http://h/x") {
		t.Errorf("http_probe 输出不对：%s", probe.Output)
	}
	// 注意：`tools.System()` 的闸门在生产原语上；这里注入的是**自己的**原语，
	// 所以哨兵不会被碰 —— 这条用例证明的是"处理器真的会去调原语"。
}

// TestVerifyToolsGateClosedSayNotExecuted 三个验证类工具在闸门关着时**如实说"未验证/未等待"**，
// 措辞点名闸门（**不返回**"端口 CLOSED / 命令跑过但失败"那个形状），落痕哨兵恒 0。
//
// 这是"闸门挂在生产原语上"在**工具层**的出口：`internal/verify` 自己的哨兵单测钉了原语那一层，
// 这一条钉"用户看到的字"（§10.4 第 55 条）。
func TestVerifyToolsGateClosedSayNotExecuted(t *testing.T) {
	deps := tools.System(tools.SystemOptions{GateEnv: emptyEnv})
	tools.ResetSentinels()
	root := t.TempDir()
	project := models.NewProjectProfile(root)
	project.DeployMethod = "compose"
	ctx := tools.NewToolContext(project, models.NewEnvFingerprint(), root)

	probe := tools.VerifyProbe(deps, pyjson.NewObjectFrom(), ctx)
	if probe.OK {
		t.Errorf("闸门关着时 verify_probe 不该成功：%s", probe.Output)
	}
	if !strings.Contains(probe.Output, "验证未执行") ||
		!strings.Contains(probe.Output, tools.EnvAllowSubprocess+"=1") {
		t.Errorf("闸门关着时要如实说「验证未执行」并点名闸门：%s", probe.Output)
	}
	if strings.Contains(probe.Output, "端口") && strings.Contains(probe.Output, "CLOSED") {
		t.Errorf("闸门关着时不许给出「端口 CLOSED」那种像探过的形状：%s", probe.Output)
	}

	wait := tools.WaitServiceReady(deps, pyjson.NewObjectFrom(pyjson.F("port", 8080)), ctx)
	if wait.OK {
		t.Errorf("闸门关着时 wait_service_ready 不该成功：%s", wait.Output)
	}
	if !strings.Contains(wait.Output, "等待未执行") {
		t.Errorf("闸门关着时的措辞不对：%s", wait.Output)
	}

	events := tools.ServiceEvents(deps, pyjson.NewObjectFrom(), ctx)
	if !events.OK && !strings.Contains(events.Output, "当前支持 k8s/helm 形态") {
		t.Errorf("compose 形态下 service_events 该提示换 logs_fetch：%s", events.Output)
	}
	// k8s 形态才会走到事件查询原语（同样被闸门挡住 → 如实"未执行"）。
	// 注意：这台机器上没装 kubectl 时参考实现**本来就**在闸门之前返回"仅检测"（ok=true）——
	// 两种结果都是诚实的，不许出现的是"看起来查过了"。
	k8sCtx := tools.NewToolContext(func() models.ProjectProfile {
		profile := models.NewProjectProfile(root)
		profile.DeployMethod = "k8s"
		return profile
	}(), models.NewEnvFingerprint(), root)
	events = tools.ServiceEvents(deps, pyjson.NewObjectFrom(), k8sCtx)
	if strings.Contains(events.Output, "环境未安装 kubectl") {
		t.Log("（本机没装 kubectl：参考实现本来就在这里返回「仅检测」，闸门没被走到）")
	} else if !events.OK && !strings.Contains(events.Output, "事件查询未执行") {
		t.Errorf("闸门关着时的措辞不对：%s", events.Output)
	} else if events.OK {
		t.Errorf("闸门关着时 service_events 不该成功：%s", events.Output)
	}

	// `env_plan` 的 k8s/helm 分支要**上抛**闸门（不返回"像跑过了"的规划）。
	//
	// ⚠ **前提必须显式造出来**（v0.56.80 修）：k8s 分支只在 `Which("kind")` 非空时才会走到
	// 子进程原语（`k8senv.Which` 只读 PATH、**有意不挂闸门**；`kind` 为空时 `cluster_plan`
	// 不碰任何进程就能给出建议）。于是"这台机器装没装 kind"会**直接决定这条判据有没有被考到**
	// ——新导入的发行版一个工具链都没装 ⇒ `cluster_plan` 成功 ⇒ `env_plan.OK == true` ⇒
	// 判据当场垮（而代码一行没动）。这正是"判据依赖宿主恰好装了什么"的典型形态。
	//
	// 修法：**只换 `Which` 的答案**（说"这台机器上有 kind"），`Run` / `GateEnv` 仍是
	// `k8senv.System(…)` 那对**真**的生产原语（真挂闸门、真关着）⇒ 前提与判据都在，
	// 但不再随宿主的 PATH 漂移。
	premiseK8s := k8senv.System(k8senv.SystemOptions{GateEnv: emptyEnv})
	realWhich := premiseK8s.Which
	premiseK8s.Which = func(name string) string {
		if name == "kind" {
			return "/usr/local/bin/kind" // 只造前提；这个文件**不必存在** —— 闸门先于任何进程拦下
		}
		return realWhich(name)
	}
	premiseDeps := deps
	premiseDeps.ClusterPlan = func(config map[string]any) (k8senv.Plan, error) {
		return k8senv.ClusterPlan(premiseK8s, config)
	}

	projectK8s := models.NewProjectProfile(root)
	projectK8s.DeployMethod = "k8s"
	projectK8s.HealthTargets = []models.HealthTarget{}
	planCtx := tools.NewToolContext(projectK8s, models.NewEnvFingerprint(), root)
	plan := tools.EnvPlan(premiseDeps, pyjson.NewObjectFrom(), planCtx)
	if plan.OK {
		t.Errorf("闸门关着时 env_plan 不该成功：%s", plan.Output)
	}
	if !strings.Contains(plan.Output, "集群规划未执行") ||
		!strings.Contains(plan.Output, tools.EnvAllowSubprocess+"=1") {
		t.Errorf("闸门关着时要如实说「集群规划未执行」并点名闸门：%s", plan.Output)
	}

	if got := tools.ExternalCalls(); got != 0 {
		t.Errorf("闸门关着时生产子进程原语被碰了 %d 次（落痕哨兵该恒 0）", got)
	}
	if got := tools.NetworkCalls(); got != 0 {
		t.Errorf("闸门关着时生产出网原语被碰了 %d 次（落痕哨兵该恒 0）", got)
	}
}

// TestT3NeverAutoApprovedThroughToolPath 把"**T3 永不自动放行**"钉在**工具路径**上
// （sandbox 那一域已有一条；这里证明"经过 tools 这一层也没被放宽"）。
func TestT3NeverAutoApprovedThroughToolPath(t *testing.T) {
	settings := []any{"auto", "confirm-once", "confirm-always", "danger", "", nil}
	for _, setting := range settings {
		analysis, err := sandbox.AnalyzeCommand(sandbox.AnalyzerDeps{Platform: func() string { return "linux" }},
			[]string{"rm", "-rf", "/"}, strPtr("/proj"))
		if err != nil {
			t.Fatalf("命令解析失败：%v", err)
		}
		decision := sandbox.DecideApproval(analysis, map[string]any{"tier3": setting},
			nil, true, nil)
		if decision.Action == sandbox.Auto {
			t.Errorf("T3 被自动放行了：setting=%v → %+v", setting, decision)
		}
	}
}

// TestSubprocessGateConstantIsIdenticalEverywhere 五处子进程闸门常量**逐字节相等**
// （§10.4 第 119 条：重复的常量要么收口、要么加守卫）。
func TestSubprocessGateConstantIsIdenticalEverywhere(t *testing.T) {
	if tools.EnvAllowSubprocess != "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS" {
		t.Fatalf("tools 的子进程闸门常量变了：%s", tools.EnvAllowSubprocess)
	}
	// 另外四处的常量（intake / compose / reuse / envfingerprint / sandbox）里，
	// sandbox 与 compose 是导出可查的；其余三处由各自的装配守卫单测钉住。
	if sandbox.EnvAllowSubprocess != tools.EnvAllowSubprocess {
		t.Errorf("sandbox 与 tools 的子进程闸门常量不同：%q vs %q",
			sandbox.EnvAllowSubprocess, tools.EnvAllowSubprocess)
	}
}

// TestNotMigratedToolsAreLoudAndNamed 未迁移登记：**P2 第二十四块起这张表空了**
// （`internal/tools` 的未迁移清单**归零** —— `kb_search` 接上了 `internal/kb` 的真实现）。
//
// 这条测试同时钉住"机制还在、而且是真的空的"：
//   - 14 个工具一个都不许再出现在未迁移清单里；
//   - `kb_search` 必须**不是**"响亮失败"回执（它是真实现）；
//   - 顺带钉住"闸门关着时的 kb_search 形状"（见下一条测试）。
func TestNotMigratedToolsAreLoudAndNamed(t *testing.T) {
	registry := tools.DefaultRegistry()
	if rest := tools.NotMigratedTools(); len(rest) != 0 {
		t.Errorf("未迁移清单没有归零：%v", rest)
	}
	for _, name := range registry.Names() {
		if tools.IsNotMigrated(name) {
			t.Errorf("%s 被登记成未迁移了，但它这一轮已经迁完", name)
		}
	}
	spec, ok := registry.Get("kb_search")
	if !ok {
		t.Fatal("kb_search 没注册（名字是给 LLM 的契约，不许消失）")
	}
	if spec.Parameters == nil {
		t.Error("kb_search 的参数 schema 为空（schema 也是契约）")
	}
	// 未迁移回执的正文仍然可生成（机制没被删掉），只是现在没有工具用它。
	if !strings.Contains(tools.NotMigratedOutput("whatever"), "尚未迁移") {
		t.Error("未迁移回执的机制被删掉了（将来接不上的工具就没有'响亮失败'可用了）")
	}
	if len(registry.Names()) != 14 {
		t.Errorf("默认工具集不是 14 个：%v", registry.Names())
	}
}

// TestKBSearchNamesTheGateWhenClosed `kb_search` 在**出网闸门关着**时如实说"未执行"
// （点名环境变量），**不是**参考实现里"静默跳过这一段"那个形状。
//
// 三条判据：
//   - 本地面照样工作（签名行 + 参考来源都在）—— 闸门只挡出网那一半；
//   - Issue 那一段是**"未执行（闸门未开：DEPLOYFIX_KB_ALLOW_NETWORK=1）"**；
//   - 落痕哨兵 `kb.NetworkCalls()==0`（**一次连接都没发**；这里走的是生产原生链路，
//     `internal/kb` 的"进门第一步"在 HTTP 原语之前就拦下了 —— 所以这条测试**不会出网**）。
func TestKBSearchNamesTheGateWhenClosed(t *testing.T) {
	tools.ResetSentinels()
	kb.ResetSentinels()
	deps := tools.System(tools.SystemOptions{GateEnv: emptyEnv})
	// 知识库入口换成假件（生产那条会去读 `~/deployfix-data/kb/kb.db`：
	// 读用户目录不在单测里做，而且结果会随这台机器变）。
	deps.GetKB = func(config map[string]any) (tools.KBSearcher, error) {
		return stubKBSearch{}, nil
	}
	repo := "https://github.com/owner/repo.git"
	project := models.NewProjectProfile(t.TempDir())
	project.GitURL = &repo
	ctx := tools.NewToolContext(project, models.NewEnvFingerprint(), t.TempDir())

	result := tools.KBSearch(deps, pyjson.NewObjectFrom(
		pyjson.F("query", "docker compose 启动失败")), ctx)
	if !result.OK {
		t.Fatalf("本地面应当照常工作（闸门只挡出网那一半）：%s", result.Output)
	}
	if !strings.Contains(result.Output, "错误签名: deadbeef00（text）") {
		t.Errorf("签名行不对：%s", result.Output)
	}
	if !strings.Contains(result.Output, "参考来源:") {
		t.Errorf("本地面命中没被写出来：%s", result.Output)
	}
	if !strings.Contains(result.Output, "未执行（闸门未开："+kb.EnvAllowNetwork+"=1）") {
		t.Errorf("出网那一段要如实说「未执行」并点名闸门：%s", result.Output)
	}
	if !strings.Contains(result.Output, "owner/repo") {
		t.Errorf("Issue 那一段要点名仓库：%s", result.Output)
	}
	if calls := kb.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却记到了 %d 次出网（落痕哨兵）", calls)
	}
	if calls := tools.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却记到了 %d 次工具层出网（落痕哨兵）", calls)
	}

	// 闸门关着时 `query` 为空仍然是一句"query 不能为空"（与参考实现同形）。
	empty := tools.KBSearch(deps, pyjson.NewObjectFrom(), ctx)
	if empty.OK || !strings.Contains(empty.Output, "query 不能为空") {
		t.Errorf("空 query 的回执不对：%+v", empty)
	}
}

// stubKBSearch 是"假知识库入口"（只在 `TestKBSearchNamesTheGateWhenClosed` 里用）：
// 回一条命中 + 一个签名，于是"本地面照常工作"与"出网那一段如实说未执行"能分开验。
type stubKBSearch struct{}

func (stubKBSearch) Search(rawError string, topK int) (*kb.SearchResult, error) {
	return &kb.SearchResult{
		Signature: &kb.SignatureView{SigHash: "deadbeef00", Kind: "text",
			Structured: map[string]any{}, Normalized: rawError},
		Hits: []*pyjson.Object{pyjson.NewObjectFrom(
			pyjson.F("doc_id", "d1"), pyjson.F("title", "标题"),
			pyjson.F("url", "https://x/1"), pyjson.F("text", "正文"),
			pyjson.F("score", 0.006557))},
		Mode: "bm25",
	}, nil
}

func (stubKBSearch) Close() {}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func emptyEnv(string) string { return "" }

func strPtr(text string) *string { return &text }

// gateProbeEngine 是"假 verify 引擎"（`TestGateOpenUsesPrimitives` 只关心原语被调到）。
// `internal/verify` 自己的闸门由它那一包的哨兵单测钉；这里只证明**工具层会去调引擎**。
type gateProbeEngine struct{}

func (gateProbeEngine) Compose(root string, targets []models.HealthTarget, cfg map[string]any,
	composeFile *string, ensure bool) (bool, []string, error) {
	return true, []string{"假 verify_compose"}, nil
}

func (gateProbeEngine) Dockerfile(root string, dockerfile *string,
	ensure bool) (bool, []string, error) {
	return true, []string{"假 verify_dockerfile"}, nil
}

func (gateProbeEngine) Script(targets []models.HealthTarget) (bool, []string, error) {
	return true, []string{"假 verify_script"}, nil
}

func (gateProbeEngine) ExecutedScript(targets []models.HealthTarget,
	scriptPath string, stdout string) (bool, []string, error) {
	return true, []string{"假 verify_executed_script"}, nil
}

func (gateProbeEngine) Local(targets []models.HealthTarget, hint string,
	bgPids []int) (bool, []string, error) {
	return true, []string{"假 verify_local"}, nil
}

func (gateProbeEngine) Services(targets []models.HealthTarget) (bool, []string, error) {
	return true, []string{"假 verify_services"}, nil
}

func (gateProbeEngine) K8s(targets []models.HealthTarget) (bool, []string, error) {
	return true, []string{"假 verify_k8s"}, nil
}

func (gateProbeEngine) Helm(targets []models.HealthTarget) (bool, []string, error) {
	return true, []string{"假 verify_helm"}, nil
}

func (gateProbeEngine) WaitK8sPods(app string, namespace string,
	timeoutS float64) (bool, []string, error) {
	return true, []string{"假 wait_k8s_pods"}, nil
}

func (gateProbeEngine) WaitPortReady(port int, timeoutS float64) (bool, []string, error) {
	return true, []string{"假 wait_port_ready"}, nil
}

func (gateProbeEngine) K8sEvents(namespace string) (bool, []string, error) {
	return true, []string{"假 k8s_events"}, nil
}

// PortOpen 回 false：这套测试只证明"工具会去调引擎"，不关心端口现场
// （回 true 会让 env_plan 多打一行"端口现在被占用"，反而盖住要断言的假策略行）。
func (gateProbeEngine) PortOpen(port int) (bool, error) { return false, nil }

var _ = filepath.Join

// fakeEmptyFS 是"什么都不存在"的假文件系统（`TestGateOpenUsesPrimitives` 只关心原语被调到）。
type fakeEmptyFS struct{}

func (fakeEmptyFS) Exists(string) bool                       { return false }
func (fakeEmptyFS) IsFile(string) bool                       { return false }
func (fakeEmptyFS) IsDir(string) bool                        { return true }
func (fakeEmptyFS) ReadBytes(string) ([]byte, error)         { return nil, os.ErrNotExist }
func (fakeEmptyFS) ReadText(string) (string, error)          { return "", os.ErrNotExist }
func (fakeEmptyFS) WriteText(string, string) error           { return nil }
func (fakeEmptyFS) MkdirAll(string) error                    { return nil }
func (fakeEmptyFS) Unlink(string) error                      { return nil }
func (fakeEmptyFS) Rename(string, string) error              { return nil }
func (fakeEmptyFS) AllFiles(string, string) []string         { return nil }
func (fakeEmptyFS) ReadDir(string) ([]tools.DirEntry, error) { return nil, nil }

var _ tools.FS = fakeEmptyFS{}
var _ = filepath.Join

func toString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return pyjson.CanonicalString(value)
}
