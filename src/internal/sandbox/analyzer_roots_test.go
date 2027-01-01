package sandbox_test

import (
	"testing"

	"deployfix/src/internal/sandbox"
)

func analysisDepsForRoots() sandbox.AnalyzerDeps {
	return sandbox.AnalyzerDeps{Platform: func() string { return "linux" }}
}

func TestAnalyzeCommandRootsMatchesSingleRootEntry(t *testing.T) {
	deps := analysisDepsForRoots()
	root := "/proj/app"
	commands := [][]string{
		{"ls", "-la"},
		{"mvn", "-f", "/proj/app/backend/pom.xml", "package"},
		{"cat", "/proj/app/README.md"},
		{"cat", "/proj/other/README.md"},
		{"rm", "-rf", "/proj/app/build"},
		{"bash", "-c", "cat /etc/passwd"},
	}
	for _, argv := range commands {
		single, err := sandbox.AnalyzeCommand(deps, argv, &root)
		if err != nil {
			t.Fatalf("单根入口出错（%v）：%v", argv, err)
		}
		multi, err := sandbox.AnalyzeCommandRoots(deps, argv, []string{root})
		if err != nil {
			t.Fatalf("多根入口出错（%v）：%v", argv, err)
		}
		if single.Tier != multi.Tier || single.Reason != multi.Reason ||
			single.Danger != multi.Danger {
			t.Errorf("argv=%v：单根给 (tier=%d, reason=%q)、多根给 (tier=%d, reason=%q) —— "+
				"两种入口必须同结论", argv, single.Tier, single.Reason, multi.Tier, multi.Reason)
		}
	}
	// 没有根（`project_root is None`）≡ 空集合：那条判定整段跳过。
	none, err := sandbox.AnalyzeCommand(deps, []string{"cat", "/proj/other/x"}, nil)
	if err != nil {
		t.Fatalf("nil 根出错：%v", err)
	}
	empty, err := sandbox.AnalyzeCommandRoots(deps, []string{"cat", "/proj/other/x"}, nil)
	if err != nil {
		t.Fatalf("空集合出错：%v", err)
	}
	if none.Tier != empty.Tier || none.Reason != empty.Reason {
		t.Errorf("`project_root=None` 与空集合必须同结论：单根 %d/%q、多根 %d/%q",
			none.Tier, none.Reason, empty.Tier, empty.Reason)
	}
}

func TestAnalyzeCommandRootsTreatsTheSecondRootAsInside(t *testing.T) {
	deps := analysisDepsForRoots()
	argv := []string{"mvn", "-f", "/proj/front/node_modules", "package"}
	single, err := sandbox.AnalyzeCommand(deps, argv, ptrOf("/proj/app"))
	if err != nil {
		t.Fatalf("单根出错：%v", err)
	}
	if single.Tier < 2 || single.Reason != "命令引用了项目根之外的绝对路径" {
		t.Fatalf("反证前提不成立：单根时应判根外路径，实际 tier=%d reason=%q",
			single.Tier, single.Reason)
	}
	single2, err := sandbox.AnalyzeCommandRoots(deps, argv, []string{"/proj/app", "/proj/front"})
	if err != nil {
		t.Fatalf("多根出错：%v", err)
	}
	if single2.Reason == "命令引用了项目根之外的绝对路径" {
		t.Errorf("第二个根里的路径仍被判「根外绝对路径」：tier=%d", single2.Tier)
	}
	outside, err := sandbox.AnalyzeCommandRoots(deps,
		[]string{"cat", "/proj/frontend/x"}, []string{"/proj/app", "/proj/front"})
	if err != nil {
		t.Fatalf("多根出错：%v", err)
	}
	if outside.Tier < 2 || outside.Reason != "命令引用了项目根之外的绝对路径" {
		t.Errorf("集合之外的绝对路径必须仍然 T2，实际 tier=%d reason=%q",
			outside.Tier, outside.Reason)
	}
	equalRoot, err := sandbox.AnalyzeCommandRoots(deps,
		[]string{"cat", "/proj/front"}, []string{"/proj/app", "/proj/front"})
	if err != nil {
		t.Fatalf("多根出错：%v", err)
	}
	if equalRoot.Tier != 2 {
		t.Errorf("参数恰好等于某个根时，老语义是 T2（parents 不含自己），实际 %d",
			equalRoot.Tier)
	}
}

func ptrOf(text string) *string { return &text }
