package tools

import (
	"errors"
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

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
	if strings.Contains(result.Output, "占用端口:") {
		t.Fatalf("刷新不许篡改接入快照的措辞（「占用端口」只属于快照）：\n%s", result.Output)
	}
}

func TestEnvInfoRefreshAllClosed(t *testing.T) {
	engine := &refreshEngine{open: map[int]bool{}}
	ctx := refreshCtx(8085)

	result := EnvironmentInfo(Deps{Verify: engine},
		pyjson.NewObjectFrom(pyjson.F("refresh", true)), ctx)

	if !strings.Contains(result.Output, "都不在监听") {
		t.Fatalf("全不通时必须明说：\n%s", result.Output)
	}
}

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
	if len(engine.probed) != 1 || engine.probed[0] != 8085 {
		t.Fatalf("只该探快照没覆盖的端口 8085，实际：%v", engine.probed)
	}
}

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
