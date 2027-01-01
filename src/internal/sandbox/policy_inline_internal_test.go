package sandbox

import (
	"strings"
	"testing"
)

func linuxAnalyzer() AnalyzerDeps {
	return AnalyzerDeps{Platform: func() string { return "linux" }}
}

func mustAnalyze(t *testing.T, argv ...string) *CommandAnalysis {
	t.Helper()
	analysis, err := AnalyzeCommand(linuxAnalyzer(), argv, nil)
	if err != nil {
		t.Fatalf("分析失败：%v", err)
	}
	return analysis
}

// TestInlineProgramIsMarkedAndForcesAQuestion 主判据：标记 + 强制询问。
func TestInlineProgramIsMarkedAndForcesAQuestion(t *testing.T) {
	analysis := mustAnalyze(t, "node", "-e", "while(true){}")
	if analysis.Tier != 2 {
		t.Fatalf("档位没判错才是前提：期望 T2，实际 T%d", analysis.Tier)
	}
	if analysis.InlineForm != "node -e" {
		t.Fatalf("应当标成内联程序：实际 %q", analysis.InlineForm)
	}
	decision := DecideApproval(analysis, map[string]any{"tier2": "auto"}, nil, false, nil)
	if decision.Action != "user" {
		t.Fatalf("tier2=auto 下内联程序仍必须问一次，实际 %+v", decision)
	}
	if !strings.Contains(decision.Reason, "当场写程序") {
		t.Fatalf("理由要说清是「当场写程序」这类：%q", decision.Reason)
	}
}

func TestInlineProgramIgnoresTheConfirmOnceMemo(t *testing.T) {
	analysis := mustAnalyze(t, "python3", "-c", "import os; os.system(\"id\")")
	decision := DecideApproval(analysis, map[string]any{"tier2": "confirm-once"},
		[]string{"t2"}, false, nil)
	if decision.Action != "user" {
		t.Fatalf("批过一次 t2 也不许放过下一次内联程序（每次的代码都不一样），实际 %+v", decision)
	}
}

// TestOrdinaryTierTwoStillFollowsTheConfig 反证：配置没被这一条顺手废掉。
func TestOrdinaryTierTwoStillFollowsTheConfig(t *testing.T) {
	analysis := mustAnalyze(t, "apt-get", "install", "-y", "curl")
	if analysis.InlineForm != "" {
		t.Fatalf("这不是内联程序：%q", analysis.InlineForm)
	}
	if decision := DecideApproval(analysis, map[string]any{"tier2": "auto"}, nil, false, nil); decision.Action != Auto {
		t.Fatalf("普通 T2 仍按配置自动放行，实际 %+v", decision)
	}
}

// TestVersionQueryStaysTierZeroAndAuto 反证：只读的版本查询一个字都不许动。
func TestVersionQueryStaysTierZeroAndAuto(t *testing.T) {
	for _, argv := range [][]string{{"node", "--version"}, {"python3", "-V"},
		{"powershell", "-NoProfile", "-Command", "Get-Process"}} {
		analysis := mustAnalyze(t, argv...)
		if analysis.Tier != 0 {
			t.Fatalf("%v 应当是 T0，实际 T%d", argv, analysis.Tier)
		}
		if decision := DecideApproval(analysis, map[string]any{"tier2": "auto"}, nil, false, nil); decision.Action != Auto {
			t.Fatalf("%v 应当自动放行，实际 %+v", argv, decision)
		}
	}
}

func TestPwshIsInTheReadOnlyRuleToo(t *testing.T) {
	readOnly := mustAnalyze(t, "pwsh", "-NoProfile", "-Command", "Get-Process")
	if readOnly.Tier != 0 {
		t.Fatalf("单条只读 pwsh 命令该是 T0（与 powershell 同等待遇），实际 T%d（%s）", readOnly.Tier, readOnly.Reason)
	}
	if decision := DecideApproval(readOnly, map[string]any{"tier2": "auto"}, nil, false, nil); decision.Action != "auto" {
		t.Fatalf("T0 只读命令应当自动放行，实际 %+v", decision)
	}
	version := mustAnalyze(t, "pwsh", "--version")
	if version.Tier != 0 {
		t.Fatalf("pwsh --version 也该是 T0，实际 T%d（%s）", version.Tier, version.Reason)
	}
	// 只读例外不许变成后门：一条只读语句后面再塞一条写操作，必须至少 T2 且问一次。
	two := mustAnalyze(t, "pwsh", "-NoProfile", "-Command",
		"Get-Process; Remove-Item -Recurse C:\\x")
	if two.Tier < 2 {
		t.Fatalf("两条语句必须至少 T2，实际 T%d（%s）", two.Tier, two.Reason)
	}
	if decision := DecideApproval(two, map[string]any{"tier2": "auto"}, nil, false, nil); decision.Action != "user" {
		t.Fatalf("两条语句的内联程序必须问一次，实际 %+v", decision)
	}
}

func TestInlineWithSeveralStatementsIsAtLeastTierTwo(t *testing.T) {
	one := mustAnalyze(t, "powershell", "-NoProfile", "-Command", "Get-Process")
	if one.Tier != 0 {
		t.Fatalf("单条只读语句仍是 T0（T0 分支不看 InlineForm），实际 T%d", one.Tier)
	}
	if one.InlineForm != "powershell -command" {
		t.Fatalf("仍应标成内联程序：%q", one.InlineForm)
	}
	two := mustAnalyze(t, "powershell", "-NoProfile", "-Command",
		"Get-Process; Remove-Item -Recurse C:\\x")
	if two.Tier < 2 {
		t.Fatalf("两条语句必须至少 T2，实际 T%d（%s）", two.Tier, two.Reason)
	}
	if decision := DecideApproval(two, map[string]any{"tier2": "auto"}, nil, false, nil); decision.Action != "user" {
		t.Fatalf("两条语句的内联程序必须问一次，实际 %+v", decision)
	}
}

func TestToDictStaysFreeOfInlineForm(t *testing.T) {
	analysis := mustAnalyze(t, "node", "-e", "1+1")
	if analysis.InlineForm == "" {
		t.Fatal("前提：这条命令应当被标成内联程序")
	}
	dict := analysis.ToDict()
	for key := range dict {
		if strings.Contains(strings.ToLower(key), "inline") {
			t.Fatalf("ToDict 里不许出现内联程序（跨语言契约）：%q", key)
		}
	}
	if len(dict) != 7 {
		t.Fatalf("字段个数变了 → 参考实现契约漂移：%v", dict)
	}
	for _, key := range []string{"argv", "segments", "tier", "danger", "reason", "family", "display"} {
		if _, ok := dict[key]; !ok {
			t.Fatalf("ToDict 少了 %q：参考实现契约漂移", key)
		}
	}
}
