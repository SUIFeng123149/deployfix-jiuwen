package tools_test

// 第 2 条（前后端分离两仓）：会话**根集合**的判据 —— `exec_command` 的 cwd 白名单。
//
// 这一组同时钉死两件事：
//  1. **单根 = 老行为**：只有一个根时，`ToolContext.ContainsRoot` 与加这一层之前那句
//     `hostpath.IsRelativeTo(cwd, hostpath.Resolve(Project.Root))` 逐条同结论
//     （既有单仓项目的判据一个字节都不许变 —— 它被金标域 `tools` 冻着）；
//  2. **多根只放宽"有哪些根"，不放宽"怎么判"**：cwd 落在任意一个根里才放行，
//     落在集合外（含"另一个根的兄弟目录"这种前缀陷阱）**照样拒绝**。

import (
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/models"
	"deployfix/src/internal/tools"
)

func newRootTestContext(root string) *tools.ToolContext {
	return tools.NewToolContext(models.ProjectProfile{Root: root},
		models.EnvFingerprint{}, "/tmp/session")
}

func TestRootSetSingleRootMatchesTheLegacyLexicalRule(t *testing.T) {
	const root = "/proj/app"
	ctx := newRootTestContext(root)
	paths := []string{
		"/proj/app",
		"/proj/app/backend",
		"/proj/app/backend/src",
		"/proj/app/../etc",  // `..` 消掉之后在根外
		"/proj/apple",       // 前缀像，其实是另一个目录
		"/proj/app/sub/../", // 归一之后仍在根内
		"/etc",
		"/",
		"/proj",
	}
	for _, path := range paths {
		want := hostpath.IsRelativeTo(hostpath.Resolve(path), hostpath.Resolve(root))
		if got := ctx.ContainsRoot(path); got != want {
			t.Errorf("ContainsRoot(%q) = %v，老判据（IsRelativeTo）给 %v —— "+
				"单根行为不许变", path, got, want)
		}
		if want && !ctx.ContainsRoot(path) {
			t.Errorf("%q 明明在根内却被拒", path)
		}
	}
	if got := ctx.Roots(); len(got) != 1 || got[0] != hostpath.Resolve(root) {
		t.Errorf("单根会话的根集合应当是 [%q]，实际 %v", hostpath.Resolve(root), got)
	}
}

func TestRootSetSecondRootWidensTheWhitelistOnlyInsideIt(t *testing.T) {
	ctx := newRootTestContext("/proj/app")
	// 反证的**前提**：还没接入组件时，第二个仓库的目录必须是被拒的。
	if ctx.ContainsRoot("/proj/front/src") {
		t.Fatal("还没接入组件，`/proj/front/src` 就被放行了 —— 白名单没在起作用")
	}
	if !ctx.RootSet.Add("/proj/front") {
		t.Fatal("RootSet.Add 应当返回 true（新根）")
	}
	if !ctx.ContainsRoot("/proj/front/src") {
		t.Error("接入组件之后，它的子目录仍被拒 —— 多根白名单没接上 exec 判据")
	}
	// **主根不许丢**（attach 只加不改）。
	if !ctx.ContainsRoot("/proj/app/backend") {
		t.Error("接入第二个根之后，主项目自己被锁在外面了")
	}
	// 集合之外的路径一律照拒（含两个根的"兄弟目录"这种前缀陷阱）。
	for _, path := range []string{"/proj/frontend", "/proj/app2", "/etc", "/proj"} {
		if ctx.ContainsRoot(path) {
			t.Errorf("%q 不在任何根里，却被放行", path)
		}
	}
	if got := len(ctx.Roots()); got != 2 {
		t.Errorf("根集合应当是 2 个，实际 %d：%v", got, ctx.Roots())
	}
}

func TestRootSetAddIsIdempotentAndNormalizes(t *testing.T) {
	set := tools.NewRootSet("/proj/app")
	if !set.Add("/proj/front/") {
		t.Fatal("第一次 Add 应当成功")
	}
	if set.Add("/proj/front") {
		t.Error("同一个根（归一后相同）不该被加第二次")
	}
	if set.Add("/proj/./front") {
		t.Error("`/proj/./front` 归一之后就是 `/proj/front`，也不该被加第二次")
	}
	if set.Add("") {
		t.Error("空根不该被加进去")
	}
	if got := len(set.List()); got != 2 {
		t.Errorf("根集合应当只有 2 个，实际 %d", got)
	}
}

// TestToolContextWithoutRootSetFallsBackToTheProjectRoot 钉住"老装配路径"（字面量造的
// `ToolContext` / 金标 / CLI）—— `RootSet` 为 nil 时必须退回单根，而不是"什么都不能写"。
//
// v0.56.93：以前这里还有一段"`AddRoot` 在 nil 时**就地建集合**"，那条路径随
// `ToolContext.AddRoot` 一起删了（它是死代码：生产上加根走 `LiveSession.AddComponent` /
// `SetProjectRoot` 里的 `rootSet.Add`）。**"nil 退回单根"本身必须继续钉住** —— 它是老金标
// 形状不退化的依据，与"要不要能加根"无关。
func TestToolContextWithoutRootSetFallsBackToTheProjectRoot(t *testing.T) {
	ctx := &tools.ToolContext{Project: models.ProjectProfile{Root: "/proj/app"}}
	if !ctx.ContainsRoot("/proj/app/backend") {
		t.Error("RootSet 为 nil 时应当退回 Project.Root（单根）")
	}
	if ctx.ContainsRoot("/etc") {
		t.Error("RootSet 为 nil 时也不许放行根外路径")
	}
	if got := ctx.Roots(); len(got) != 1 || got[0] != hostpath.Resolve("/proj/app") {
		t.Errorf("RootSet 为 nil 时 Roots() 应当退化成 [%q]，实际 %v", hostpath.Resolve("/proj/app"), got)
	}
}

// TestExecUsesTheRootSetForCwdAndAnalysis 是**接线守卫**：判据写好了，还得真的接在
// `exec_command` 上 —— 源码里少一句 `ctx.Roots()`，多根白名单就只是个摆设。
func TestExecUsesTheRootSetForCwdAndAnalysis(t *testing.T) {
	raw, err := os.ReadFile("exec.go")
	if err != nil {
		t.Fatalf("读 exec.go 失败：%v", err)
	}
	source := string(raw)
	for _, anchor := range []string{
		"ctx.ContainsRoot(cwd)",        // cwd 白名单走根集合
		"ctx.Roots()",                  // "根外绝对路径"那条判定也按集合来
		"sandbox.AnalyzeCommandRoots(", // 多根入口
		"cwd 越界（严格限定项目根内）",             // 拒绝文案没变（用户看得见的那句）
	} {
		if !strings.Contains(source, anchor) {
			t.Errorf("`internal/tools/exec.go` 里找不到 %q —— 根集合没接在 exec 上", anchor)
		}
	}
	if strings.Contains(source, "sandbox.AnalyzeCommand(\n") {
		t.Error("exec.go 又回去调单根入口 `AnalyzeCommand` 了 —— 多根会被误判 T2")
	}
}
