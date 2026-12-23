package tools

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

// P1-⑪（v0.56.108）：环境事实的**刷新通道**。
//
// 审计原文：「`env_info` / `env_plan` 增加 refresh 语义（或至少让端口冲突预检重新扫一次）。」
// 改前两个工具都只念 `ctx.Env` —— 那是**接入那一刻**采集的快照；而"端口被残留进程占着"
// 恰恰是接入之后才发生的事（上次部署没退干净、模型自己起过一版）。模型永远看不到
// 当下的占用，于是这个最常见的根因它连猜都猜不到。

// refreshEngine 记录 PortOpen 被探了哪些端口，并按 open 表回答。
type refreshEngine struct {
	shapeFakeEngine
	open     map[int]bool
	openErr  error
	probed   []int
	openCall int
}

func (e *refreshEngine) PortOpen(port int) (bool, error) {
	e.probed = append(e.probed, port)
	e.openCall++
	if e.openErr != nil {
		return false, e.openErr
	}
	return e.open[port], nil
}

func refreshCtx(targets ...int) *ToolContext {
	health := []models.HealthTarget{}
	for _, port := range targets {
		value := port
		health = append(health, models.HealthTarget{Port: &value, Origin: "ports"})
	}
	env := models.NewEnvFingerprint()
	ctx := NewToolContext(models.ProjectProfile{
		Root:          "/proj",
		DeployMethod:  "compose",
		HealthTargets: health,
	}, env, "/sess/s1")
	return ctx
}

// TestEnvInfoWithoutRefreshIsByteIdentical 判据①：默认（不传 refresh）必须**逐字节**
// 等于老输出 —— 金标里 4 条 `env_info_*` 用例冻的就是这段文本，多一个字符都算契约变更。
func TestEnvInfoWithoutRefreshIsByteIdentical(t *testing.T) {
	engine := &refreshEngine{open: map[int]bool{8085: true}}
	ctx := refreshCtx(8085)
	before := EnvironmentInfo(Deps{Verify: engine}, pyjson.NewObjectFrom(), ctx)

	if engine.openCall != 0 {
		t.Fatalf("没传 refresh 就不许探端口，实际探了 %d 次：%v", engine.openCall, engine.probed)
	}
	if strings.Contains(before.Output, "实时探测") {
		t.Fatalf("没传 refresh 却出现了实时探测行：%q", before.Output)
	}

	// 显式 refresh=false 也必须与省略参数完全同形（模型两种写法都可能出现）。
	explicit := EnvironmentInfo(Deps{Verify: engine},
		pyjson.NewObjectFrom(pyjson.F("refresh", false)), ctx)
	if explicit.Output != before.Output {
		t.Fatalf("refresh=false 与省略参数的输出必须一致：\n%s\n---\n%s", before.Output, explicit.Output)
	}
	if engine.openCall != 0 {
		t.Fatalf("refresh=false 也不许探端口，实际探了 %d 次", engine.openCall)
	}
}

// TestEnvInfoRefreshProbesTheLivePorts 判据②：refresh=true 时探当前健康目标端口，
// 并把"谁在监听 / 谁不在"如实写出来。
func TestEnvInfoRefreshProbesTheLivePorts(t *testing.T) {
	engine := &refreshEngine{open: map[int]bool{8085: true}}
	ctx := refreshCtx(8085, 9000)

	result := EnvironmentInfo(Deps{Verify: engine},
		pyjson.NewObjectFrom(pyjson.F("refresh", true)), ctx)

	if result.Output == "" || !result.OK {
		t.Fatalf("env_info 永远 OK：%+v", result)
	}
	if got, want := engine.probed, []int{8085, 9000}; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("必须探全部健康目标端口（升序）：%v", got)
	}
	for _, want := range []string{"实时探测", "8085", "9000", "在监听", "不在监听"} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("输出缺 %q：\n%s", want, result.Output)
		}
	}
	// 快照里**没有**端口（NewEnvFingerprint 是空的）⇒ 老的那行"占用端口"不许凭空出现。
	if strings.Contains(result.Output, "占用端口:") {
		t.Fatalf("刷新不许篡改接入快照的措辞（「占用端口」只属于快照）：\n%s", result.Output)
	}
}

// TestEnvInfoRefreshAllClosed 判据②的反面：一个都不通时也要明说"都不在监听"，
// 而不是沉默（沉默会让模型以为"没输出 = 没问题"）。
func TestEnvInfoRefreshAllClosed(t *testing.T) {
	engine := &refreshEngine{open: map[int]bool{}}
	ctx := refreshCtx(8085)

	result := EnvironmentInfo(Deps{Verify: engine},
		pyjson.NewObjectFrom(pyjson.F("refresh", true)), ctx)

	if !strings.Contains(result.Output, "都不在监听") {
		t.Fatalf("全不通时必须明说：\n%s", result.Output)
	}
}

// TestEnvInfoRefreshNoTargets 判据③：没有观测目标时**不探**（探谁？），
// 但要说清"怎么才能有目标"—— 这正是审计里"无路可走会把模型推向造假"的同一条。
func TestEnvInfoRefreshNoTargets(t *testing.T) {
	engine := &refreshEngine{open: map[int]bool{}}
	ctx := refreshCtx()

	result := EnvironmentInfo(Deps{Verify: engine},
		pyjson.NewObjectFrom(pyjson.F("refresh", true)), ctx)

	if engine.openCall != 0 {
		t.Fatalf("没有目标就一个端口都不许探：%v", engine.probed)
	}
	for _, want := range []string{"无观测端口", "wait_service_ready", "verify_probe"} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("输出缺 %q：\n%s", want, result.Output)
		}
	}
}

// TestEnvInfoRefreshGateClosedIsNotSilence 判据④：闸门关着（原语回错）时
// **如实说未执行**，绝不把"没探"说成"没开"（§10.4 第 55 条）。
func TestEnvInfoRefreshGateClosedIsNotSilence(t *testing.T) {
	engine := &refreshEngine{
		open:    map[int]bool{},
		openErr: errors.New("网络探测未执行（闸门未开：DEPLOYFIX_VERIFY_ALLOW_NETWORK=1）"),
	}
	ctx := refreshCtx(8085)

	result := EnvironmentInfo(Deps{Verify: engine},
		pyjson.NewObjectFrom(pyjson.F("refresh", true)), ctx)

	if !strings.Contains(result.Output, "未执行") || !strings.Contains(result.Output, "闸门未开") {
		t.Fatalf("闸门关着必须如实说未执行：\n%s", result.Output)
	}
	if strings.Contains(result.Output, "都不在监听") {
		t.Fatalf("闸门关着时**不许**说「不在监听」（那是把没探说成没开）：\n%s", result.Output)
	}
}

// TestEnvPlanReportsLiveOnlyConflicts 判据⑤：`env_plan` 的端口冲突预检除了看接入快照，
// 还必须在**快照没标占用的**目标端口上做一次即时探测 —— 且文案要标清来源，
// 免得模型把"接入时就被占"与"会话期间才被占"混为一谈。
func TestEnvPlanReportsLiveOnlyConflicts(t *testing.T) {
	engine := &refreshEngine{open: map[int]bool{8085: true}}
	env := models.NewEnvFingerprint()
	env.PortsInUse = []int{9000} // 快照里 9000 被占，8085 没有
	ctx := NewToolContext(models.ProjectProfile{
		Root:          "/proj",
		DeployMethod:  "compose",
		HealthTargets: []models.HealthTarget{{Port: intPtr(8085), Origin: "ports"}, {Port: intPtr(9000), Origin: "ports"}},
	}, env, "/sess/s1")

	result := EnvPlan(Deps{Verify: engine}, pyjson.NewObjectFrom(), ctx)

	if !strings.Contains(result.Output, "端口占用冲突") {
		t.Fatalf("快照冲突那条必须仍在：\n%s", result.Output)
	}
	if !strings.Contains(result.Output, "端口现在被占用（实时探测）") {
		t.Fatalf("必须报出「只在实时探测里」的冲突：\n%s", result.Output)
	}
	// 只探快照里**没被占**的那个：9000 已经在快照里，再探一次是浪费且会产生两行重复告警。
	if len(engine.probed) != 1 || engine.probed[0] != 8085 {
		t.Fatalf("只该探快照没覆盖的端口 8085，实际：%v", engine.probed)
	}
}

// TestEnvPlanWithoutTargetsIsUnchanged 判据⑤的反证：没有健康目标时**一次都不探**，
// 输出逐字节保持老形状（金标 13 条 env_plan 用例里 12 条是这种）。
func TestEnvPlanWithoutTargetsIsUnchanged(t *testing.T) {
	engine := &refreshEngine{open: map[int]bool{}}
	ctx := NewToolContext(models.ProjectProfile{Root: "/proj", DeployMethod: "compose"},
		models.NewEnvFingerprint(), "/sess/s1")

	result := EnvPlan(Deps{Verify: engine}, pyjson.NewObjectFrom(), ctx)

	if engine.openCall != 0 {
		t.Fatalf("没有目标就一个端口都不许探：%v", engine.probed)
	}
	if strings.Contains(result.Output, "实时探测") {
		t.Fatalf("没有目标却出现了实时探测行：\n%s", result.Output)
	}
}

func intPtr(value int) *int { return &value }
