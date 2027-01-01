package web_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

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

func TestRunSessionCallsBackfillOnBringup(t *testing.T) {
	calls := calledNames(t, "run.go")
	if calls["backfillSafely"] == 0 {
		t.Error("`internal/web/run.go` 里找不到 `backfillSafely(` 的调用 —— " +
			"会话收尾的回填接线被删了？那条记录会永远停在半份事实（没有端口、没有启动命令 ⇒ " +
			"界面「启动」按钮按不动）")
	}
	source, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatalf("读 run.go 失败：%v", err)
	}
	if !strings.Contains(string(source), `"bringup"`) {
		t.Error(`run.go 里找不到 "bringup" 字面量 —— 回填该只在部署托底那一条会话上做`)
	}
}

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
}
