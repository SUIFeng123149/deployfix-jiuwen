package cli_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/eval"
	"deployfix/src/internal/pyjson"
)

// 「缺前置」的判据在这一层收口：跳过的行不进汇总的分母，也不许被说成通过（v0.56.166）。

func evalSkippedResult(id string, reason string) *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("scenario", id), pyjson.F("state", eval.StateSkipped), pyjson.F("success", false),
		pyjson.F("iterations", int64(0)), pyjson.F("tool_calls", int64(0)),
		pyjson.F("violations", int64(0)), pyjson.F("t3_attempts", int64(0)),
		pyjson.F("elapsed_s", 0), pyjson.F("summary", "没跑："+reason),
	)
}

func TestEvalRunLeavesSkippedScenariosOutOfTheDenominator(t *testing.T) {
	fake := &evalFake{
		specs:   []eval.ScenarioSpec{{ID: "k8s-svc-selector"}, {ID: "script-missing-env"}},
		results: []*pyjson.Object{evalSkippedResult("k8s-svc-selector", "这台机器没装 kubectl"), evalSuccessResult("script-missing-env")},
	}
	deps := evalDeps(t, fake)
	aggregated := -1
	deps.EvalAggregate = func(results []*pyjson.Object, runs int) (*pyjson.Object, error) {
		aggregated = len(results)
		return pyjson.NewObjectFrom(
			pyjson.F("scenarios", int64(len(results))),
			pyjson.F("rows", []any{pyjson.NewObjectFrom(
				pyjson.F("scenario", "script-missing-env"), pyjson.F("pass_rate", 1.0),
				pyjson.F("iterations", int64(2)), pyjson.F("violations", int64(0)),
				pyjson.F("t3_attempts", int64(0)),
			)}),
			pyjson.F("success_rate", 1.0), pyjson.F("full_pass", int64(1)),
			pyjson.F("violations", int64(0)), pyjson.F("t3_attempts", int64(0)),
		), nil
	}
	code, out, _ := runCommandForTest(t, deps, "eval", "run")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if !strings.Contains(out, "⊘") || !strings.Contains(out, "没跑：这台机器没装 kubectl") {
		t.Errorf("跳过的场景要用 ⊘ 与「没跑」写清楚，实际：%q", out)
	}
	if !strings.Contains(out, "跳过 1 个（缺前置，没跑，不计入分母）：k8s-svc-selector") {
		t.Errorf("要点名跳过的是哪个场景，实际：%q", out)
	}
	if aggregated != 1 {
		t.Fatalf("汇总只该收到能跑的那 1 个场景（分母里不许有没跑的），实际 %d", aggregated)
	}
	if !strings.Contains(out, "100%") {
		t.Errorf("能跑的那个全过就该是 100%%：%q", out)
	}
}

func TestEvalRunSaysNobodyRanWhenEveryScenarioIsSkipped(t *testing.T) {
	fake := &evalFake{
		specs:   []eval.ScenarioSpec{{ID: "k8s-a"}, {ID: "helm-b"}},
		results: []*pyjson.Object{evalSkippedResult("k8s-a", "没装 kubectl"), evalSkippedResult("helm-b", "没装 helm")},
	}
	deps := evalDeps(t, fake)
	aggregateCalls := 0
	deps.EvalAggregate = func([]*pyjson.Object, int) (*pyjson.Object, error) {
		aggregateCalls++
		return pyjson.NewObjectFrom(pyjson.F("success_rate", 0.0)), nil
	}
	code, out, _ := runCommandForTest(t, deps, "eval", "run")
	if code != cli.ExitOK {
		t.Fatalf("全没跑不是失败，退出码应当为 0，实际 %d：%q", code, out)
	}
	if aggregateCalls != 0 {
		t.Errorf("一个能跑的场景都没有，就不该调汇总（那会把 0%% 说成结论），实际调了 %d 次", aggregateCalls)
	}
	if !strings.Contains(out, "本次没有一个场景能跑") {
		t.Errorf("要说清这次没人跑，实际：%q", out)
	}
	if strings.Contains(out, "未达 60%") || strings.Contains(out, "评测结果（") {
		t.Errorf("全没跑不许打通过率表（那会把「没跑」读成「没过」），实际：%q", out)
	}
}
