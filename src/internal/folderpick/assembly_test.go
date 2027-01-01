package folderpick_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/folderpick"
)

func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := folderpick.System()
	checks := []struct {
		name  string
		value any
	}{
		{"SelfExe", system.SelfExe},
		{"LookPath", system.LookPath},
		{"Run", system.Run},
	}
	// "别悄悄少一个"这条不变：nil 判据 3 个 + 零值判据 1 个（GOOS）= `InjectionPointCount`。
	if len(checks)+1 != folderpick.InjectionPointCount {
		t.Fatalf("注入点个数变了：单测列了 %d 个（%d 个 nil 判据 + 1 个零值判据 GOOS）、包自报 %d 个",
			len(checks)+1, len(checks), folderpick.InjectionPointCount)
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
	if assemblyguard.Nilable(system.GOOS) {
		t.Error("GOOS 竟然成了可 nil 的类型 —— 判据与字段类型脱节了（上面那张表该多一行）")
	}
	if system.GOOS == "" {
		t.Error("生产装配漏了注入点：GOOS（空串 = 缺）")
	}
	if system.Run == nil {
		t.Fatal("System().Run 必须是 proc.RunText（真子进程原语）")
	}
}

func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := folderpick.System()
	drops := []struct {
		name string
		drop func(d *folderpick.Deps)
	}{
		{"GOOS", func(d *folderpick.Deps) { d.GOOS = "" }},
		{"SelfExe", func(d *folderpick.Deps) { d.SelfExe = nil }},
		{"LookPath", func(d *folderpick.Deps) { d.LookPath = nil }},
		{"Run", func(d *folderpick.Deps) { d.Run = nil }},
	}
	if len(drops) != folderpick.InjectionPointCount {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), folderpick.InjectionPointCount)
	}
	for _, drop := range drops {
		func() {
			broken := base
			drop.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			broken.Require()
		}()
	}
}

func TestNoNewGateInThisLayer(t *testing.T) {
	for _, name := range []string{"folderpick.go", "system.go"} {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", name, err)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), name, source, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", name, err)
		}
		offenders := []string{}
		ast.Inspect(parsed, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if ok && literal.Kind == token.STRING && strings.Contains(literal.Value, "DEPLOYFIX_") {
				offenders = append(offenders, literal.Value)
			}
			return true
		})
		if len(offenders) > 0 {
			t.Errorf("%s 里出现了 `DEPLOYFIX_` 字面量（%v）—— 本层不新增闸门（闸门只挂在生产原语上）",
				name, offenders)
		}
	}
}
