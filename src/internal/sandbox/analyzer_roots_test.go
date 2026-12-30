package sandbox_test

// 第 2 条（前后端分离两仓）：`AnalyzeCommandRoots`（多根）的判据。
//
// 单根那条路（`AnalyzeCommand`）是**金标域 `sandbox` 冻着的**：这里逐条对账"同一个根、
// 两种入口给同一个结论"，把"多根这条新入口悄悄改了老语义"当场钉死。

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
		{"cat", "/proj/other/README.md"}, // 根外绝对路径 → T2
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
	// ⚠ 用**严格在下层**的路径：老判据是 `project_root in Path(arg).parents`，
	// 而 `Path(p).parents` **不含 p 自己** ⇒ 参数恰好等于某个根时照样算"根外"。
	// 这是参考实现的既有语义（金标冻着），多根版逐字继承，不在这里"顺手修好"。
	argv := []string{"mvn", "-f", "/proj/front/node_modules", "package"}
	// 反证的前提：只有主根时，第二个仓库的绝对路径必须带根外路径原因。
	// 项目内构建命令本身是 T1，所以这里断言原因，不把最终级别写死。
	single, err := sandbox.AnalyzeCommand(deps, argv, ptrOf("/proj/app"))
	if err != nil {
		t.Fatalf("单根出错：%v", err)
	}
	if single.Tier < 2 || single.Reason != "命令引用了项目根之外的绝对路径" {
		t.Fatalf("反证前提不成立：单根时应判根外路径，实际 tier=%d reason=%q",
			single.Tier, single.Reason)
	}
	// 多根：第二个仓库的路径算根内 ⇒ 不再因为"根外绝对路径"被抬到 T2。
	single2, err := sandbox.AnalyzeCommandRoots(deps, argv, []string{"/proj/app", "/proj/front"})
	if err != nil {
		t.Fatalf("多根出错：%v", err)
	}
	if single2.Reason == "命令引用了项目根之外的绝对路径" {
		t.Errorf("第二个根里的路径仍被判「根外绝对路径」：tier=%d", single2.Tier)
	}
	// 而**集合之外**的绝对路径照样 T2。
	outside, err := sandbox.AnalyzeCommandRoots(deps,
		[]string{"cat", "/proj/frontend/x"}, []string{"/proj/app", "/proj/front"})
	if err != nil {
		t.Fatalf("多根出错：%v", err)
	}
	if outside.Tier < 2 || outside.Reason != "命令引用了项目根之外的绝对路径" {
		t.Errorf("集合之外的绝对路径必须仍然 T2，实际 tier=%d reason=%q",
			outside.Tier, outside.Reason)
	}
	// 顺带把上面那条老语义也钉住（免得下一轮有人"顺手修好"改掉金标行为）。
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
