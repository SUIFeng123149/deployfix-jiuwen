package eval

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// 这几条钉的是「缺前置 ⇒ 没跑」这条口径本身：判据不在这里，在 requires.go 的文档里。

func TestScenarioRequirementsReadsTheDeclaration(t *testing.T) {
	if got, err := scenarioRequirements(map[string]any{}); err != nil || got != nil {
		t.Fatalf("没声明 requires 应当什么也不说，实际 %v / %v", got, err)
	}
	if got, err := scenarioRequirements(map[string]any{"requires": []any{"kubectl"}}); err != nil || len(got) != 1 || got[0] != "kubectl" {
		t.Fatalf("应当读出一条 kubectl，实际 %v / %v", got, err)
	}
	// 空白项丢掉，前后空格去掉：写 YAML 的人不该被空格坑。
	got, err := scenarioRequirements(map[string]any{"requires": []any{" k8s-cluster ", "", "helm"}})
	if err != nil || len(got) != 2 || got[0] != "k8s-cluster" || got[1] != "helm" {
		t.Fatalf("应当只留两条非空前置，实际 %v / %v", got, err)
	}
	// meta 不是映射 ⇒ 退化成「没声明」，不报错（与 occupy_ports 的响亮报错刻意不同）。
	if got, err := scenarioRequirements([]any{"x"}); err != nil || got != nil {
		t.Fatalf("meta 不是映射时不该报错，实际 %v / %v", got, err)
	}
	if _, err := scenarioRequirements(map[string]any{"requires": "kubectl"}); err == nil {
		t.Fatal("requires 写成字符串（不是列表）必须响亮报错")
	}
	if _, err := scenarioRequirements(map[string]any{"requires": []any{1}}); err == nil {
		t.Fatal("requires 里不是字符串必须响亮报错")
	}
}

// fakeRun 记录调用次数并按 argv 回放事先摆好的结果。
type fakeRun struct {
	calls  int
	result RunResult
	err    error
}

func (f *fakeRun) run(argv []string, cwd string, timeoutSeconds int) (RunResult, error) {
	f.calls++
	return f.result, f.err
}

func TestMissingRequirementTellsTheFourOutcomesApart(t *testing.T) {
	ok := &fakeRun{}
	if detail := missingRequirement(Deps{Run: ok.run}, RequireKubectl); detail != "" {
		t.Fatalf("跑得通就该返回空串，实际 %q", detail)
	}

	closed := &fakeRun{err: ErrSubprocessGateClosed}
	if detail := missingRequirement(Deps{Run: closed.run}, RequireHelm); !strings.Contains(detail, EnvAllowSubprocess) {
		t.Fatalf("闸门关着必须点出那支环境变量，实际 %q", detail)
	}

	missing := &fakeRun{err: &exec.Error{Name: "kubectl", Err: exec.ErrNotFound}}
	if detail := missingRequirement(Deps{Run: missing.run}, RequireKubectl); !strings.Contains(detail, "没装") {
		t.Fatalf("缺可执行文件要说「没装」，实际 %q", detail)
	}

	broken := &fakeRun{err: errors.New("fork/exec: permission denied")}
	if detail := missingRequirement(Deps{Run: broken.run}, RequireDocker); !strings.Contains(detail, "没法确认") {
		t.Fatalf("问不出结论就说「没法确认」，实际 %q", detail)
	}

	nonzero := &fakeRun{result: RunResult{ReturnCode: 7, Stderr: "permission denied\nmore"}}
	detail := missingRequirement(Deps{Run: nonzero.run}, RequireHelm)
	if !strings.Contains(detail, "退出码 7") || !strings.Contains(detail, "permission denied") {
		t.Fatalf("装了但跑不起来要说退出码与首行原因，实际 %q", detail)
	}
	if strings.Contains(detail, "more") {
		t.Fatalf("只该抄 stderr 第一行，实际 %q", detail)
	}

	if detail := missingRequirement(Deps{Run: ok.run}, "ssh-target"); !strings.Contains(detail, "不认识") {
		t.Fatalf("不认识的前置必须点出来，实际 %q", detail)
	}
}

func TestK8sClusterNeedsBothTheBinaryAndAReachableCluster(t *testing.T) {
	// kubectl 都没有：先说「连不上集群」，别让人以为只是集群没起。
	absent := &fakeRun{err: &exec.Error{Name: "kubectl", Err: exec.ErrNotFound}}
	if detail := missingRequirement(Deps{Run: absent.run}, RequireK8sCluster); !strings.Contains(detail, "连不上集群") {
		t.Fatalf("kubectl 都没装时要先说是集群连不上，实际 %q", detail)
	}

	// kubectl 在、cluster-info 退回非 0：装了但连不上集群。
	unreachable := &fakeRun{result: RunResult{ReturnCode: 1, Stderr: "The connection to the server localhost:8080 was refused"}}
	detail := missingRequirement(Deps{Run: unreachable.run}, RequireK8sCluster)
	if !strings.Contains(detail, "集群") || !strings.Contains(detail, "退出码 1") {
		t.Fatalf("集群连不上要如实说，实际 %q", detail)
	}

	reachable := &fakeRun{}
	if detail := missingRequirement(Deps{Run: reachable.run}, RequireK8sCluster); detail != "" {
		t.Fatalf("集群通就该返回空串，实际 %q", detail)
	}
}

func TestScenarioWithoutRequiresNeverProbes(t *testing.T) {
	counter := &fakeRun{}
	reason, err := scenarioSkipReason(Deps{Run: counter.run}, map[string]any{"occupy_ports": []any{}})
	if err != nil || reason != "" {
		t.Fatalf("没声明前置就不该跳过，实际 %q / %v", reason, err)
	}
	if counter.calls != 0 {
		t.Fatalf("没声明前置时一次探测都不该发（金标 calls 靠这条不变），实际发了 %d 次", counter.calls)
	}
}

func TestSkippedRowKeepsTheOrdinaryShape(t *testing.T) {
	row := skippedScenario("k8s-svc-selector", "这台机器没装 kubectl（kubectl version --client 起不来）")
	fields := row.Fields()
	keys := make([]string, 0, len(fields))
	for _, field := range fields {
		keys = append(keys, field.Key)
	}
	want := []string{"scenario", "state", "success", "iterations", "tool_calls", "violations", "t3_attempts", "elapsed_s", "summary"}
	if len(keys) != len(want) {
		t.Fatalf("键数应当与正常结果一致（%d），实际 %v", len(want), keys)
	}
	for index, key := range want {
		if keys[index] != key {
			t.Fatalf("键序第 %d 位应当是 %q，实际 %q（全部：%v）", index, key, keys[index], keys)
		}
	}
	if state, _ := row.Get("state"); state != StateSkipped {
		t.Fatalf("状态应当是 SKIPPED，实际 %v", state)
	}
	summary, _ := row.Get("summary")
	text, _ := summary.(string)
	if !strings.HasPrefix(text, "没跑：") || !strings.Contains(text, "kubectl") {
		t.Fatalf("summary 要说清「没跑」与缺什么，实际 %q", text)
	}
	if success, _ := row.Get("success"); success != false {
		t.Fatalf("没跑不许算成功，实际 %v", success)
	}
}
