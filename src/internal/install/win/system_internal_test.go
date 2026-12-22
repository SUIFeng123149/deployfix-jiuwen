package win

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/install"
)

// 跨包"实现已迁、登记没销"那一类的守卫（第六批合并轮，结清 `UnregisterARP` 旧账）。
//
// **背景**：`win_setup.unregister_arp` 的真实现从 P4 第五块起就在 `arp.go` 里，
// 但父层 `internal/install` 的 `Deps.UnregisterARP` 一直是个回 `NotMigratedError` 的桩 ——
// 因为 `internal/install/win` 已经 import 父层，父层反过来 import 本层就是一个**包环**。
// 正解 = **调用方装配处注入**（`System()` 里的 `wireParentUnregisterARP`）。
//
// 两条断言**缺一不可**：只钉行为，`System()` 忘了调那个函数照样绿；只钉结构，
// 那个函数写错了（比如没真覆盖字段）也照样绿。

// TestParentUnregisterARPIsInjectedAtAssembly 行为面（**三段，缺一段就有洞**）：
//
//	① 父层 `install.System()` 的**装配缺省**必须响亮（回 `NotMigratedError`）；
//	② 过了本层注入之后，那一个字段**不再是**"未迁移"（跨平台同判据：Linux 上真实现第一步
//	   就因 `os.name != "nt"` 回 `(false, nil)`，Windows 上闸门关着回 `ErrRegistryGateClosed`
//	   —— 两者都不是"未迁移"）；
//	③ **判别性**那一段：注入进去的必须是**本层的真实现**，不是一个"回 nil 的空壳"。
//	   ② 单独看有个洞 —— 空壳也满足"不是未迁移"。所以这里再拿一份**假 deps**
//	   （`OSName() == "nt"` + 注册表闸门关着）走同一格：真实现回 `GateClosedError`，
//	   空壳回 `nil`，当场分得开。
func TestParentUnregisterARPIsInjectedAtAssembly(t *testing.T) {
	closed := func(string) string { return "" } // 所有闸门关着：一次都不碰机器
	deps := System(SystemOptions{GateEnv: closed})
	base := install.System(install.SystemOptions{GateEnv: closed})

	if err := base.UnregisterARP(); !install.IsNotMigrated(err) {
		t.Fatalf("父层装配缺省必须响亮回「未迁移」，实测：%v", err)
	}
	wireParentUnregisterARP(&base, deps)
	err := base.UnregisterARP()
	if install.IsNotMigrated(err) {
		t.Errorf("注入之后父层那一个字段仍是「未迁移」：%v（注入没有生效）", err)
	}

	// ③ 判别性：假 deps（是 Windows + 闸门关着）⇒ 必须是**本层真实现**的那句回错。
	fake := Deps{
		OSName:            func() string { return "nt" },
		WinregAvailable:   func() error { return nil },
		GateEnv:           closed,
		DeleteRegistryKey: func(string, string) error { return nil },
	}
	base2 := install.System(install.SystemOptions{GateEnv: closed})
	wireParentUnregisterARP(&base2, fake)
	err2 := base2.UnregisterARP()
	if err2 == nil || !IsGateClosed(err2) {
		t.Errorf("注入的必须是本层真实现（假 deps + 闸门关着 ⇒ GateClosedError），实测：%v", err2)
	}
}

// TestSystemCallsTheParentInjection 结构面：`System()` **必须**调那个注入函数。
//
// 用 `go/parser` 只看源码（不带 `ParseComments`）：注释里解释这件事是允许的，
// 要抓的是"真的调了"。
func TestSystemCallsTheParentInjection(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位源码路径")
	}
	parsed, err := parser.ParseFile(
		token.NewFileSet(), filepath.Join(filepath.Dir(file), "system.go"), nil, 0)
	if err != nil {
		t.Fatalf("解析 system.go 失败：%v", err)
	}
	found := false
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == "wireParentUnregisterARP" {
			found = true
		}
		return true
	})
	if !found {
		t.Error("System() 必须调 `wireParentUnregisterARP(&base, deps)` —— " +
			"否则父层 `Deps.UnregisterARP` 会一直停在「装配缺省」上（卸载不会清 ARP 条目）")
	}
}

// TestUnregisterARPIsNotRegisteredAsUnmigrated 本层**不再**把 `unregister_arp`
// 登记成"没迁"：真实现就在本包（登记在本层表里 = 一条假欠账）。
func TestUnregisterARPIsNotRegisteredAsUnmigrated(t *testing.T) {
	for _, name := range NotMigratedFunctions() {
		if strings.Contains(name, "unregister_arp") {
			t.Errorf("本层仍把 `unregister_arp` 登记成未迁移：%s", name)
		}
	}
}
