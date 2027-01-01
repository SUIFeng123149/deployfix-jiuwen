package verify

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVerifyWinserviceIsAThinForwarder(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位源码路径")
	}
	path := filepath.Join(filepath.Dir(file), "winservice.go")
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}

	forbidden := []string{"Microsoft", "Startup", "binPath=", "schtasks", "nssm",
		"systemctl", "deployfix-", "startup-folder", "xdg-autostart", "scheduled-task",
		"systemd-user", ".cmd", ".desktop", "[Unit]", "[Desktop Entry]"}
	ast.Inspect(parsed, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		for _, needle := range forbidden {
			// `MechanismSCM` 那条转发是 `winservice.MechanismSCM`（选择器，不是字面量），
			// 所以这里只看字符串字面量。
			if strings.Contains(literal.Value, needle) {
				t.Errorf("verify/winservice.go 里又出现了只属于 internal/winservice 的字面量 %q：%s",
					needle, literal.Value)
			}
		}
		return true
	})

	called := false
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := selector.X.(*ast.Ident)
		if ok && pkg.Name == "winservice" &&
			(selector.Sel.Name == "PlanInstall" || selector.Sel.Name == "StartupDir" ||
				selector.Sel.Name == "StartupEntryPath" || selector.Sel.Name == "StartupEntryScript") {
			called = true
		}
		return true
	})
	if !called {
		t.Error("verify/winservice.go 没有转发任何一个 winservice.* 函数 —— 薄转发被拆掉了")
	}
}
