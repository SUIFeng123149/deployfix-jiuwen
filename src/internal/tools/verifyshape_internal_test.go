package tools

import (
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

// P2-⑦（v0.56.103）判据①：**形态读一次不复核**。
//
// 真机事故（会话 `s9a53d4386f`，2026-10-16）：接入时项目目录还是空的 ⇒ `deploy_method=unknown`；
// agent 随后自己写了 `docker-compose.yml` 并起了容器，可 `verify_probe` **仍然**按 `unknown`
// 走 `verify_script` ⇒ "无端口观测目标" ⇒ 恒失败；同时它的收工说明写着"已成功部署并运行"。
// 形态在会话里变了，工具面却一直读接入那一刻的快照 —— 这条判据钉住"现读一次并告警"。

// shapeFakeEngine 只记"调了哪条策略"，用来证明**分派真的换了**。
type shapeFakeEngine struct {
	called   string
	scriptOK bool
	// waitOK 是 `wait_service_ready` 那条路的返回（与 scriptOK 分开：判据③ 要能单独摆布"等到了"）。
	waitOK bool
	lines  []string
}

func (e *shapeFakeEngine) hit(name string) (bool, []string, error) {
	e.called = name
	return e.scriptOK, e.lines, nil
}

func (e *shapeFakeEngine) Compose(string, []models.HealthTarget, map[string]any,
	*string, bool) (bool, []string, error) {
	return e.hit("compose")
}

func (e *shapeFakeEngine) Dockerfile(string, *string, bool) (bool, []string, error) {
	return e.hit("dockerfile")
}

func (e *shapeFakeEngine) Script([]models.HealthTarget) (bool, []string, error) {
	return e.hit("script")
}
func (e *shapeFakeEngine) ExecutedScript([]models.HealthTarget,
	string, string) (bool, []string, error) {
	return e.hit("executed_script")
}

func (e *shapeFakeEngine) Local([]models.HealthTarget, string, []int) (bool, []string, error) {
	return e.hit("local")
}

func (e *shapeFakeEngine) Services([]models.HealthTarget) (bool, []string, error) {
	return e.hit("services")
}

func (e *shapeFakeEngine) K8s([]models.HealthTarget) (bool, []string, error) {
	return e.hit("k8s")
}

func (e *shapeFakeEngine) Helm([]models.HealthTarget) (bool, []string, error) {
	return e.hit("helm")
}

func (e *shapeFakeEngine) WaitK8sPods(string, string, float64) (bool, []string, error) {
	return e.hit("wait_k8s_pods")
}

func (e *shapeFakeEngine) WaitPortReady(int, float64) (bool, []string, error) {
	e.called = "wait_port_ready"
	return e.waitOK, e.lines, nil
}

func (e *shapeFakeEngine) K8sEvents(string) (bool, []string, error) {
	return e.hit("k8s_events")
}

// PortOpen 是 env_info(refresh) / env_plan 即时预检用的（v0.56.108，P1-⑪）。
// 默认回 false：这套测试只关心"调了哪条策略"，不关心端口现场。
func (e *shapeFakeEngine) PortOpen(int) (bool, error) { return false, nil }

// shapeWarner 是 `tools.StateWarner` 的假件（**只记不推**）。
type shapeWarner struct{ warnings []string }

func (w *shapeWarner) EmitLogLine(string) {}

func (w *shapeWarner) EmitStateWarning(message string) {
	w.warnings = append(w.warnings, message)
}

func shapeCtx(method string, warn *shapeWarner, recheck func(string) string) *ToolContext {
	base := NewToolContext(models.ProjectProfile{Root: "/proj", DeployMethod: method},
		models.NewEnvFingerprint(), "/sess/s1")
	if method == "script" {
		base.ScriptEvidence = &ScriptEvidence{
			Path: "/proj/deploy.sh", Stdout: "deployed from script",
		}
	}
	base.Events = warn
	base.RecheckDeployMethod = recheck
	return base
}

// TestVerifyProbeRechecksTheShapeAndWarns 判据①的正面：接入 `unknown`、盘上已是 `compose`
// ⇒ 按 compose 验证，并推一条 `state_warning`（含"接入时是…现在盘上是…"）。
func TestVerifyProbeRechecksTheShapeAndWarns(t *testing.T) {
	warn := &shapeWarner{}
	engine := &shapeFakeEngine{scriptOK: true}
	deps := Deps{Verify: engine}
	ctx := shapeCtx("unknown", warn, func(root string) string {
		if root != "/proj" {
			t.Fatalf("现读形态用的根不对：%q", root)
		}
		return "compose"
	})

	VerifyProbe(deps, pyjson.NewObjectFrom(), ctx)

	if engine.called != "compose" {
		t.Fatalf("形态变了却仍按 %q 验证 —— 判据① 没生效", engine.called)
	}
	if len(warn.warnings) != 1 {
		t.Fatalf("形态变了必须推**一条** state_warning，实际 %d 条：%v", len(warn.warnings), warn.warnings)
	}
	message := warn.warnings[0]
	for _, want := range []string{"unknown", "compose", "接入时"} {
		if !strings.Contains(message, want) {
			t.Fatalf("告警没说清「接入时是 X、现在盘上是 Y」：%q（缺 %q）", message, want)
		}
	}
	// 采纳后写回 ctx：同一轮里后续工具（wait_service_ready / service_events）跟着一致，
	// 且**不会**每条工具调用都再告警一次。
	if ctx.Project.DeployMethod != "compose" {
		t.Fatalf("采纳后必须写回 ctx.Project.DeployMethod：%q", ctx.Project.DeployMethod)
	}
	VerifyProbe(deps, pyjson.NewObjectFrom(), ctx)
	if len(warn.warnings) != 1 {
		t.Fatalf("同一次会话里第二次验证不许再告警（应幂等）：%v", warn.warnings)
	}
}

// TestVerifyProbeAlignsDockerfileIntakeToRecordedScript 钉住「PLAN 实际走 script、
// 验证却仍按 dockerfile 去 docker build」的错位：工作流把 PLAN 观察到的有效方式写进
// `.deployfix/deploy-method.json`，verify_probe 的现读接缝读到后必须改走 script。
func TestVerifyProbeAlignsDockerfileIntakeToRecordedScript(t *testing.T) {
	warn := &shapeWarner{}
	engine := &shapeFakeEngine{scriptOK: true}
	ctx := shapeCtx("dockerfile", warn, func(root string) string {
		if root != "/proj" {
			t.Fatalf("现读形态用的根不对：%q", root)
		}
		return "script"
	})

	VerifyProbe(Deps{Verify: engine}, pyjson.NewObjectFrom(), ctx)

	if engine.called != "script" {
		t.Fatalf("PLAN 已按 script 部署，验证却走了 %q —— 部署/验证口径没对齐", engine.called)
	}
	if ctx.Project.DeployMethod != "script" {
		t.Fatalf("采纳后必须写回 ctx.Project.DeployMethod：%q", ctx.Project.DeployMethod)
	}
	if len(warn.warnings) != 1 {
		t.Fatalf("口径被纠正时必须推一条 state_warning，实际 %d 条：%v", len(warn.warnings), warn.warnings)
	}
	for _, want := range []string{"dockerfile", "script"} {
		if !strings.Contains(warn.warnings[0], want) {
			t.Fatalf("告警没同时说清接入形态与实际形态：%q（缺 %q）", warn.warnings[0], want)
		}
	}
}

// TestVerifyProbeKeepsTheOldShapeWhenNothingChanged 判据①的反证：nil / 同值 / `""` / `unknown`
// 四种形状都必须**逐字节保持老行为**（不换策略、不告警）——
// 这是"宁缺勿滥"：现读没探到（`unknown`/`""`）不是"形态变了"的证据。
func TestVerifyProbeKeepsTheOldShapeWhenNothingChanged(t *testing.T) {
	cases := []struct {
		name    string
		method  string
		recheck func(string) string
	}{
		{"nil 注入点（金标假件 / CLI 装配）", "unknown", nil},
		{"现读同值", "compose", func(string) string { return "compose" }},
		{"现读回空串（没探到）", "unknown", func(string) string { return "" }},
		{"现读回 unknown（没探到）", "script", func(string) string { return "unknown" }},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			warn := &shapeWarner{}
			engine := &shapeFakeEngine{scriptOK: true}
			ctx := shapeCtx(item.method, warn, item.recheck)
			VerifyProbe(Deps{Verify: engine}, pyjson.NewObjectFrom(), ctx)
			if len(warn.warnings) != 0 {
				t.Fatalf("没变就不许告警：%v", warn.warnings)
			}
			if ctx.Project.DeployMethod != item.method {
				t.Fatalf("没变就不许改 ctx.Project.DeployMethod：%q", ctx.Project.DeployMethod)
			}
			if item.method == "unknown" && engine.called != "script" {
				t.Fatalf("%s: unknown 必须仍走 script，实际 %q",
					item.name, engine.called)
			}
			if item.method == "compose" && engine.called != "compose" {
				t.Fatalf("%s: compose 必须仍走 compose，实际 %q",
					item.name, engine.called)
			}
			if item.method == "script" && engine.called != "executed_script" {
				// This fixture carries a fresh success receipt. The unknown
				// fixtures above are the no-receipt Script assertions.
				t.Fatalf("%s: script 的成功回执必须走 executed_script，实际 %q",
					item.name, engine.called)
			}
		})
	}
}

// TestEnvPlanReadsTheAlignedDeployMethod 钉住规划/验证同源：env_plan 不再只读接入快照，
// 与 verify_probe / wait_service_ready 共用 liveDeployMethod 的现读接缝。
func TestEnvPlanReadsTheAlignedDeployMethod(t *testing.T) {
	ctx := shapeCtx("dockerfile", &shapeWarner{}, func(string) string { return "script" })
	got := EnvPlan(Deps{}, pyjson.NewObjectFrom(), ctx)
	if !strings.HasPrefix(got.Output, "部署方式: script\n") {
		t.Fatalf("env_plan 必须与验证口径一致（script），实际：%q", got.Output)
	}
	if ctx.Project.DeployMethod != "script" {
		t.Fatalf("采纳后必须写回 ctx.Project.DeployMethod：%q", ctx.Project.DeployMethod)
	}
}

// TestVerifyProbeGivesANextStepWhenThereIsNothingToProbe 判据②：
// `unknown` + 空 `health_targets` 时不能只回"false" —— 必须说清下一步怎么做。
//
// 真机事故同一条：模型**正是因为无路可走**才去造了一个 nginx compose 壳（那比"承认查不了"
// 更像"修好了"）。"无路可走"会把模型推向造假。
func TestVerifyProbeGivesANextStepWhenThereIsNothingToProbe(t *testing.T) {
	engine := &shapeFakeEngine{scriptOK: false,
		lines: []string{"script 部署方式：无 compose 服务模型；M4 提供端口/进程探测",
			"⚠ 无端口观测目标：本验证仅确认脚本执行路径，未检测任何服务可访问——" +
				"若项目应提供服务端口，请在健康目标中补充端口后再验收"}}
	ctx := shapeCtx("unknown", &shapeWarner{}, nil)
	got := VerifyProbe(Deps{Verify: engine}, pyjson.NewObjectFrom(), ctx)

	if got.OK {
		t.Fatalf("无观测目标不许算通过：%q", got.Output)
	}
	for _, want := range []string{"下一步", "wait_service_ready", "docker-compose.yml"} {
		if !strings.Contains(got.Output, want) {
			t.Fatalf("「无路可走」必须给出路（缺 %q）：%q", want, got.Output)
		}
	}
	// 原两行**逐字保留**（verify 域金标冻着它们，工具面只负责往后追加）。
	if !strings.HasPrefix(got.Output, "script 部署方式：无 compose 服务模型；M4 提供端口/进程探测\n"+
		"⚠ 无端口观测目标：") {
		t.Fatalf("verify 侧的两行必须逐字在前（金标口径）：%q", got.Output)
	}
}

// TestVerifyProbeDoesNotNagWhenThereWereTargets 判据②的反证：有健康目标就别贴这段
// —— 那时真正的失败行会被「下一步」淹掉，模型会去建目标而不是修失败。
func TestVerifyProbeDoesNotNagWhenThereWereTargets(t *testing.T) {
	engine := &shapeFakeEngine{scriptOK: false, lines: []string{"端口 8080: CLOSED"}}
	ctx := shapeCtx("script", &shapeWarner{}, nil)
	port := 8080
	ctx.Project.HealthTargets = []models.HealthTarget{{Port: &port}}

	got := VerifyProbe(Deps{Verify: engine}, pyjson.NewObjectFrom(), ctx)
	if strings.Contains(got.Output, "下一步") {
		t.Fatalf("已经有观测目标时不许再贴「下一步怎么建目标」：%q", got.Output)
	}
	if !strings.Contains(got.Output, "端口 8080: CLOSED") {
		t.Fatalf("真正的失败证据被吞了：%q", got.Output)
	}
}

// TestVerifyProbeDoesNotNagWhenItPassed 判据②的第二条反证：**通过**了就没什么"下一步"可说。
func TestVerifyProbeDoesNotNagWhenItPassed(t *testing.T) {
	engine := &shapeFakeEngine{scriptOK: true, lines: []string{"验证通过（假件）"}}
	ctx := shapeCtx("unknown", &shapeWarner{}, nil)
	got := VerifyProbe(Deps{Verify: engine}, pyjson.NewObjectFrom(), ctx)
	if !got.OK || strings.Contains(got.Output, "下一步") {
		t.Fatalf("通过时不许贴失败的下一步：ok=%v %q", got.OK, got.Output)
	}
}

// 判据③（v0.56.106）：**`wait_service_ready` 探通的端口要变成可观测目标**。
//
// 真机事故（会话 `s492ac7e53a`，2026-10-18，`D:\LabSystem` ← RuoYi-Vue3）：`verify_probe` 回
// 「⚠ 无端口观测目标」并给出三条出路，模型老老实实照第 ① 条做了**两次**
// （`wait_service_ready(port=80)` 两次都 OPEN ✓），可下一次 `verify_probe` 的输出**一字不差**
// 还是那句「⚠ 无端口观测目标」—— 因为 `WaitServiceReady` 只调 `WaitPortReady`，**一个字节都
// 不写回** `ctx.Project.HealthTargets`。工具让模型走的那条路是**死路**，模型只能空转或编。
//
// 所以这里钉的是**状态真的变了**：等通之后 `HealthTargets` 里多一条该端口的目标，且随后
// `verify_probe` 不再贴「下一步怎么建目标」（那时它已经有目标可探了）。
func TestWaitServiceReadyRegistersTheProbedPort(t *testing.T) {
	engine := &shapeFakeEngine{waitOK: true, lines: []string{"端口 127.0.0.1:80 OPEN ✓"}}
	ctx := shapeCtx("unknown", &shapeWarner{}, nil)

	got := WaitServiceReady(Deps{Verify: engine}, pyjson.NewObjectFrom(pyjson.F("port", 80)), ctx)
	if !got.OK {
		t.Fatalf("假件说等了、就应该回 ok：%q", got.Output)
	}
	// 输出必须**逐字**保持"verify 侧怎么说就怎么说"（工具面只加状态，不改证据）。
	if got.Output != "端口 127.0.0.1:80 OPEN ✓" {
		t.Fatalf("等到的证据必须原样透传：%q", got.Output)
	}
	if len(ctx.Project.HealthTargets) != 1 {
		t.Fatalf("等通之后必须登记一条可观测目标，实际 %d 条：%+v",
			len(ctx.Project.HealthTargets), ctx.Project.HealthTargets)
	}
	target := ctx.Project.HealthTargets[0]
	if target.Port == nil || *target.Port != 80 {
		t.Fatalf("登记的端口不对：%+v", target)
	}
	// `Origin` 必须是 compose 分支唯一会探的那个值（`ports`）；写别的值在 compose 下会被跳过。
	if target.Origin != "ports" {
		t.Fatalf("Origin 必须是 ports（compose 只探这个值）：%q", target.Origin)
	}

	// 同一端口再等一次：**幂等**（真机会话里会反复 wait），不许堆重复目标。
	WaitServiceReady(Deps{Verify: engine}, pyjson.NewObjectFrom(pyjson.F("port", 80)), ctx)
	if len(ctx.Project.HealthTargets) != 1 {
		t.Fatalf("同一端口重复登记了：%+v", ctx.Project.HealthTargets)
	}

	// 有了目标之后，`verify_probe` 不该再贴「下一步怎么建目标」—— 那条路的入口已经走通了。
	probe := VerifyProbe(Deps{Verify: engine}, pyjson.NewObjectFrom(), ctx)
	if strings.Contains(probe.Output, "下一步") {
		t.Fatalf("已经有观测目标了，不许再贴「下一步怎么建目标」：%q", probe.Output)
	}
}

// 判据③的反证：**没等到**就不许登记 —— 没通就不是"可观测目标"。把它登记成"这条端口应该活着"
// 会让随后每一轮 `verify_probe` 都带一条固定的 CLOSED 噪音，反而更难查。
func TestWaitServiceReadyDoesNotRegisterWhenItTimedOut(t *testing.T) {
	engine := &shapeFakeEngine{waitOK: false, lines: []string{"端口 127.0.0.1:8080 超时未监听"}}
	ctx := shapeCtx("unknown", &shapeWarner{}, nil)

	got := WaitServiceReady(Deps{Verify: engine}, pyjson.NewObjectFrom(pyjson.F("port", 8080)), ctx)
	if got.OK {
		t.Fatalf("假件说超时、不许回 ok：%q", got.Output)
	}
	if len(ctx.Project.HealthTargets) != 0 {
		t.Fatalf("没等到就不许登记目标：%+v", ctx.Project.HealthTargets)
	}
}

// 判据③的第二条反证：**k8s 分支**不碰 `HealthTargets`（它等的是 Pod，不是宿主端口）。
func TestWaitServiceReadyK8sDoesNotRegisterAHostPort(t *testing.T) {
	engine := &shapeFakeEngine{waitOK: true, lines: []string{"pod/a ready"}}
	ctx := shapeCtx("k8s", &shapeWarner{}, nil)

	WaitServiceReady(Deps{Verify: engine},
		pyjson.NewObjectFrom(pyjson.F("app", "a"), pyjson.F("port", 80)), ctx)
	if engine.called != "wait_k8s_pods" {
		t.Fatalf("k8s 形态必须走 wait_k8s_pods：%q", engine.called)
	}
	if len(ctx.Project.HealthTargets) != 0 {
		t.Fatalf("k8s 分支不许登记宿主端口：%+v", ctx.Project.HealthTargets)
	}
}
