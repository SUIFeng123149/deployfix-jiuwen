package web_test

// 会话收尾那条链的**结构面判据**（P3 第十三块 · W3）。
//
// 为什么需要它（`go-lessons` 第 218 条：**判据在、分支没被走到** / **判据住在另一个执行面**）：
// `internal/web/backfill_test.go` 与金标域 `backfill` 冻的都是 `BackfillDeployed` 这一层 ——
// 而"`RunSession` 在会话收尾**真的调了它**、`Build` 真的把注入面递进去了"这两件事
// **没有**任何运行时判据（跑一次真会话要 LLM 与网络，本机跑不了）。
//
// 所以这里用 `go/parser` 钉两件事（与 `acceptance/40` ⑫.6 同一套做法）：
//
//	① `run.go` 的 `runSessionInner` 里必须**真的出现** `backfillSafely(` 调用；
//	② `web.go` 给 `RunSession` 的选项里必须**真的出现** `Backfill:` 那一格。
//
// ⚠ **判据强度上限（如实登记）**：这是**字符串/调用名**判据 —— 把调用写成
// `if false { backfillSafely(...) }`（死代码）时照样绿。它拦的是"谁把这条接线删了/
// 漏了"；"回填真的写对了 `deployed.json`"由 `backfill_test.go` 的真 IO 与真机
// `acceptance/47` ④ 组判红。
//
// ③（v0.56.96）：回填调用点必须**真的把组件清单递进去**（`Components: session.Components()`）
// —— 见 `TestRunSessionPassesComponentsIntoBackfill`。同样是字面量判据。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// calledNames 收集一个 Go 文件里**所有被调用的**标识符/选择子名字（`foo(` 与 `pkg.foo(` 都算）。
func calledNames(t *testing.T, path string) map[string]int {
	t.Helper()
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", path, err)
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", path, err)
	}
	out := map[string]int{}
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			out[fun.Name]++
		case *ast.SelectorExpr:
			out[fun.Sel.Name]++
		}
		return true
	})
	return out
}

// TestRunSessionCallsBackfillOnBringup：① 会话收尾真的调了回填。
func TestRunSessionCallsBackfillOnBringup(t *testing.T) {
	calls := calledNames(t, "run.go")
	if calls["backfillSafely"] == 0 {
		t.Error("`internal/web/run.go` 里找不到 `backfillSafely(` 的调用 —— " +
			"会话收尾的回填接线被删了？那条记录会永远停在半份事实（没有端口、没有启动命令 ⇒ " +
			"界面「启动」按钮按不动）")
	}
	// 它必须在 `mission == "bringup"` 那一支里（参考实现就是 `if self.mission == "bringup"`）：
	// 判据是 `run.go` 里同时出现 `"bringup"` 字面量与这次调用。
	source, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	if !strings.Contains(string(source), `"bringup"`) {
		t.Error(`run.go 里找不到 "bringup" 字面量 —— 回填该只在部署托底那一条会话上做`)
	}
}

// TestRunSessionPassesComponentsIntoBackfill —— v0.56.96（在册缺陷④）的**接线判据**。
//
// 为什么单独钉这一条（`go-lessons` 第 218 条：判据在、分支没被走到）：
// `componentDispatches` 是纯函数、`TestBackfillDispatchesCommandsToAttachedComponent` 也真写了盘，
// 但那两条都**自己**把组件清单递进 `BackfillInput` —— `run.go` 若哪天漏了
// `Components: session.Components()`，组件行就又回到"已接入，等待部署"，而上面两条**照样全绿**。
func TestRunSessionPassesComponentsIntoBackfill(t *testing.T) {
	source, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	if !strings.Contains(string(source), "Components: session.Components()") {
		t.Error("`run.go` 的回填调用点里找不到 `Components: session.Components()` —— " +
			"组件清单没递进去 ⇒ 接入的组件行永远拿不到 start_cmds / 端口，" +
			"卡片上的「一键启动」对它是空按钮（在册缺陷④又回来了）")
	}
}

// TestRunSessionPassesAccessPointsIntoBackfill —— v0.56.107（在册缺陷③）的**接线判据**。
//
// 与上面那条同一条理由（`go-lessons` 第 218 条：判据在、分支没被走到）：
// `observedEntryPort` 是纯函数、`TestBackfillEntryPortFallsBackToObservedAccessPoints`
// 也真写了盘，但那条用例**自己**把访问点递进 `BackfillInput` —— `run.go` 若哪天漏了
// `AccessPoints: session.accessPointsOrNil()`，登记表的入口端口又会退回 MySQL 的 3307，
// 而上面那条用例照样全绿。
func TestRunSessionPassesAccessPointsIntoBackfill(t *testing.T) {
	source, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	if !strings.Contains(string(source), "AccessPoints: session.accessPointsOrNil()") {
		t.Error("`run.go` 的回填调用点里找不到 `AccessPoints: session.accessPointsOrNil()` —— " +
			"观测到的访问点没递进去 ⇒ 健康目标里只有基础设施时（LabSystem 的 compose 只有 " +
			"mysql/redis），登记表的 port/url 又会记成 MySQL 的宿主端口（在册缺陷③又回来了）")
	}
}

// TestBuildPassesBackfillIntoRunSession：② `Build` 真的把注入面递给了会话运行器。
func TestBuildPassesBackfillIntoRunSession(t *testing.T) {
	calls := calledNames(t, "web.go")
	if calls["RunSession"] == 0 {
		t.Fatal("`internal/web/web.go` 里找不到 `RunSession(` 的调用")
	}
	source, err := os.ReadFile("web.go")
	if err != nil {
		t.Fatalf("读 web.go 失败：%v", err)
	}
	// `Backfill: backfillDeps` 那一格（结构化：找 `Backfill:` 这个键）。
	if !strings.Contains(string(source), "Backfill:") {
		t.Error("`web.go` 里找不到 `Backfill:` 那一格 —— `RunSession` 拿不到回填注入面，会当场 panic " +
			"（或者更糟：被 `backfillSafely` 吞掉 ⇒ 静默不回填）")
	}
	// 生产装配那 10 项逐项**非 nil** 的判据在 `backfill_test.go` 的
	// `TestBackfillAssemblyIsComplete`（那一份是运行时判据，比这里的字面量判据强）。
}
