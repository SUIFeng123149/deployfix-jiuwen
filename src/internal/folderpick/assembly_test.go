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

// 装配守卫（P3 第十三块）：这一层最危险的错误不是"某一句话术算错"，而是**注入点悄悄缺一个**——
// 缺 `LookPath` 就永远找不到选择器（用户看到"这台机器弹不出来"，其实是装配缺了一块）、
// 缺 `Run` 连子进程都起不来、缺 `SelfExe` 拼出的 argv 第一个元素是空串。
//
// 两条判据：① 生产装配逐项非 nil（且与 `InjectionPointCount` 对账）；
// ② 逐项 drop → `Require()` 必须 **panic 且点名那一个**。
//
// ⚠ **值类型装箱进 `any` 之后不等于 nil**（§10.4 第 69 条）：所以 drop 那一条必须在
// `Deps` 上**直接置 nil**，不能走 `any` 中转 —— 中转过的 nil 判不出来，守卫会退化成摆设。

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := folderpick.System()
	// ⚠ 这张表**只列可 nil 的 Kind**（`func` / interface / `map` / `slice` / `chan` / `ptr`）。
	// `GOOS` 是 `string` —— **不可能为 nil**，装进 `any` 之后 `== nil` 恒假（§10.4 第 69 条），
	// 所以它**不在**这张表里：它的"缺"是**空串**，单独用零值判据（见下）。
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
	// `GOOS` 的零值判据（空串 = 缺；`Require()` 也是这么判的）。
	// 顺带钉住"它的类型没有被改成可 nil 的" —— 类型一变，这行就该删、上面那张表就该多一行。
	if assemblyguard.Nilable(system.GOOS) {
		t.Error("GOOS 竟然成了可 nil 的类型 —— 判据与字段类型脱节了（上面那张表该多一行）")
	}
	if system.GOOS == "" {
		t.Error("生产装配漏了注入点：GOOS（空串 = 缺）")
	}
	// `System().Run` **必须**是真原语（`proc.RunText`）——不许被谁换成打桩。
	// 判据：真起一个子进程能不能拿到输出（走 `Pick` 之外最短的那条路：`ChooseFolder`
	// 的"起不来"分支也要经过 Run）。这里只钉"接上了"，真起进程由 `folderpick_test.go` 钉。
	if system.Run == nil {
		t.Fatal("System().Run 必须是 proc.RunText（真子进程原语）")
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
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

// TestNoNewGateInThisLayer：**本层不新增闸门**（第 176 / 193 条：先数原语、再定闸门数）。
//
// 原语只有一个（起一个短命子进程 = `proc.RunText`），而这一面是**用户主动点击的交互面**
// （与 `internal/deployed` 的 `open-folder` 同一档，参考实现里也没有闸门）——
// 凭空造一道会让引擎在默认配置下连"浏览…"都点不动，那不是防护。
//
// 判据走 `go/parser` 的**字符串字面量**扫描（与 `acceptance/40` ⑫.7 同一口径）：
// 注释里提到 `DEPLOYFIX_` 不算（那是说明），代码里出现才算。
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
