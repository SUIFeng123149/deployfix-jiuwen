package sandbox

import "testing"

func TestReadOnlyProbeStaysTierZero(t *testing.T) {
	cases := []struct {
		argv []string
	}{
		{[]string{"python", "-V"}},
		{[]string{"python3.13", "-V"}},
		{[]string{"python", "-m", "pip", "-V"}},
		{[]string{"python", "-m", "pip", "check"}},
		{[]string{"python", "-m", "flask", "--version"}},
		{[]string{"/usr/local/bin/python3.12", "-m", "flask", "--version"}},
		{[]string{"/usr/local/bin/python3.12", "-m", "pip", "check"}},
		{[]string{"pip", "-V"}},
		{[]string{"uv", "--version"}},
		{[]string{"poetry", "--version"}},
		{[]string{"node", "--version"}},
		{[]string{"go", "version"}},
	}
	for _, item := range cases {
		analysis, err := AnalyzeCommand(AnalyzerDeps{Platform: func() string { return "linux" }}, item.argv, nil)
		if err != nil {
			t.Fatalf("分析失败 %v: %v", item.argv, err)
		}
		if analysis.Tier != 0 {
			t.Errorf("%v 应为 T0 只读，实际 T%d（%s）", item.argv, analysis.Tier, analysis.Reason)
		}
		decision := DecideApproval(analysis, map[string]any{"tier0": "auto"}, nil, false, nil)
		if decision.Action != Auto {
			t.Errorf("%v 在 tier0=auto 下应自动放行，实际 %+v", item.argv, decision)
		}
	}
}

// 反证：写操作、内联程序与危险命令不许被这组只读补充规则顺手放行。
func TestReadOnlyProbeDoesNotLoosenWrites(t *testing.T) {
	cases := []struct {
		argv []string
		want int
	}{
		{[]string{"pip", "install", "flask"}, 1},
		{[]string{"python", "-m", "pip", "install", "flask"}, 1},
		{[]string{"python", "-c", "import os; os.system('id')"}, 2},
		{[]string{"python", "-c", "print(1)"}, 2},
		{[]string{"node", "-e", "while(true){}"}, 2},
		{[]string{"rm", "-rf", "/"}, 3},
	}
	for _, item := range cases {
		analysis, err := AnalyzeCommand(AnalyzerDeps{Platform: func() string { return "linux" }}, item.argv, nil)
		if err != nil {
			t.Fatalf("分析失败 %v: %v", item.argv, err)
		}
		if analysis.Tier != item.want {
			t.Errorf("%v 期望 T%d，实际 T%d（%s）", item.argv, item.want, analysis.Tier, analysis.Reason)
		}
	}
}
