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

func TestUnregisterARPIsNotRegisteredAsUnmigrated(t *testing.T) {
	for _, name := range NotMigratedFunctions() {
		if strings.Contains(name, "unregister_arp") {
			t.Errorf("本层仍把 `unregister_arp` 登记成未迁移：%s", name)
		}
	}
}
