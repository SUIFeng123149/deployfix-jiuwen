package tools_test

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
	if ctx.ContainsRoot("/proj/front/src") {
		t.Fatal("还没接入组件，`/proj/front/src` 就被放行了 —— 白名单没在起作用")
	}
	if !ctx.RootSet.Add("/proj/front") {
		t.Fatal("RootSet.Add 应当返回 true（新根）")
	}
	if !ctx.ContainsRoot("/proj/front/src") {
		t.Error("接入组件之后，它的子目录仍被拒 —— 多根白名单没接上 exec 判据")
	}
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
