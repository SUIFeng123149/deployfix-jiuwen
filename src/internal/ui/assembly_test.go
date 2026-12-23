package ui_test

// 装配守卫（P4 第八块）：这一层最危险的错误不是"某一句话术算错"，而是**注入点悄悄缺一个** ——
// 缺 `TargetEncoding` 就永远按 utf-8 判（GBK 控制台重新蹦出 `✓`、整条命令崩）、
// 缺 `CanEncode` 就永远"能编码"（符号降级一次都不发生）、缺 `ReadFile` 回放直接空转。
//
// 四条判据：① 生产装配逐项非 nil（且与 `InjectionPointCount` 对账）；
// ② 逐项 drop → `Require()` 必须 **panic 且点名那一个**；
// ③ **本层一道闸门都没有**：全包**零个 `DEPLOYFIX_` 字面量**、零个 `Gate*` 标识符、
//    危险原语调用**逐个白名单**（第 176 / 193 条：没有原语可挂的闸门 = 假账，
//    所以"零闸门"这件事本身也要能被机械判）；
// ④ `harden_streams` 留在「Go 版不需要」表里，而且**不许有人造出空壳步骤**（AST 判）。
//
// ⚠ **值类型装箱进 `any` 之后不等于 nil**（§10.4 第 69 条）：drop 那一条必须在 `*Deps` 上
// **直接置 nil**，不能走 `any` 中转。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/ui"
)

func systemForTest(t *testing.T) ui.Deps {
	t.Helper()
	return ui.System(ui.SystemOptions{Stdout: io.Discard})
}

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	deps := systemForTest(t)
	checks := []struct {
		name  string
		value any
	}{
		{"TargetEncoding", deps.TargetEncoding},
		{"CanEncode", deps.CanEncode},
		{"ReadFile", deps.ReadFile},
		{"Sleep", deps.Sleep},
		{"Stdout", deps.Stdout},
	}
	if len(checks) != ui.InjectionPointCount {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), ui.InjectionPointCount)
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestInjectionPointCountMatchesStruct 是**清单自己的锚**：`Deps` 的函数字段数必须等于
// `InjectionPointCount`（"加了钩子忘了改那个数"当场红）。
func TestInjectionPointCountMatchesStruct(t *testing.T) {
	typ := reflect.TypeOf(ui.Deps{})
	funcFields := []string{}
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		if field.Type.Kind() == reflect.Func {
			funcFields = append(funcFields, field.Name)
		}
	}
	if len(funcFields) != ui.InjectionPointCount {
		t.Fatalf("`Deps` 有 %d 个函数字段（%v）、包自报 %d 个",
			len(funcFields), funcFields, ui.InjectionPointCount)
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := systemForTest(t)
	drops := []struct {
		name string
		drop func(d *ui.Deps)
	}{
		{"TargetEncoding", func(d *ui.Deps) { d.TargetEncoding = nil }},
		{"CanEncode", func(d *ui.Deps) { d.CanEncode = nil }},
		{"ReadFile", func(d *ui.Deps) { d.ReadFile = nil }},
		{"Sleep", func(d *ui.Deps) { d.Sleep = nil }},
		{"Stdout", func(d *ui.Deps) { d.Stdout = nil }},
	}
	if len(drops) != ui.InjectionPointCount {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), ui.InjectionPointCount)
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

// TestMakeConsoleRefusesMissingHost 没有宿主 Console 时**当场 panic 点名**（不静默退回
// "什么都不打印" —— 那就是"看起来做过了"）。
func TestMakeConsoleRefusesMissingHost(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("MakeConsole(deps, nil) 没有 panic（= 假装配的入口）")
		}
	}()
	ui.MakeConsole(systemForTest(t), nil)
}

// TestNotNeededTableIsLoudAndHasNoShellStep ④ `harden_streams` 留在「Go 版不需要」表里，
// 而且**不许造空壳步骤**（用 AST 判：全包没有 `HardenStreams` 这个标识符）。
func TestNotNeededTableIsLoudAndHasNoShellStep(t *testing.T) {
	if ui.NotNeededIsEmpty() {
		t.Error("NotNeededSteps() 被清空了 —— 「Go 版不需要」也必须逐条写理由")
	}
	steps := ui.NotNeededSteps()
	if len(steps) != 1 {
		t.Fatalf("「Go 版不需要」表应当只有 1 条（harden_streams），实际 %d 条", len(steps))
	}
	if !strings.Contains(steps[0].Function, "harden_streams") {
		t.Errorf("第一条必须点名 `harden_streams`：%s", steps[0].Function)
	}
	if len(strings.TrimSpace(steps[0].Why)) < 80 {
		t.Errorf("理由太短（要写清「为什么不需要」+「判据落在哪」）：%s", steps[0].Why)
	}
	for _, needle := range []string{"SafeText", "NotNeededModules"} {
		if !strings.Contains(steps[0].Why, needle) {
			t.Errorf("理由里必须提到 %s（判据落在哪 / 与哪张表同一口径）：%s", needle, steps[0].Why)
		}
	}
	for _, name := range uiPackageIdentifiers(t) {
		if strings.Contains(name, "Harden") || strings.Contains(name, "Reconfigure") {
			t.Errorf("有人给 `harden_streams` 造了空壳步骤：%s（那就是「看起来做过了」的假账）", name)
		}
	}
}

// ── ③ 本层没有原语 ⇒ 一道闸门都不许造（机械判据）─────────────────────────────

// 危险原语调用的白名单：本包**只许**出现这些（全部是只读查询 / 往调用方给的 Writer 写字）。
// 每加一项都要问："它是不是"起子进程 / 写盘 / 出网 / 改注册表 / 提权"？"
var allowedCalls = map[string]string{
	"os.ReadFile":             "读会话目录里的 transcript.jsonl（只读）",
	"os.Getenv":               "读 locale 环境变量（只读）",
	"os.Stdout":               "进程标准输出（落点，不是写盘）",
	"os.IsNotExist":           "读错误分类（只读）",
	"syscall.NewLazyDLL":      "Windows 平台上加载 kernel32（只读查询的入口）",
	"syscall.UTF16FromString": "Windows 宽字符转换（纯计算）",
	"syscall.Stdout":          "标准输出句柄（查询控制台状态）",
	"syscall.Stderr":          "标准错误句柄（查询控制台状态）",
}

// TestNoGateAndNoDangerousPrimitive ③ 全包零闸门 + 危险原语逐个白名单。
//
// 这一条是"**没有原语可挂的闸门不许造**"（第 176 / 193 条）的机械判据：不是"忘了加闸门"，
// 而是"数过原语了：一个都没有"。判据自身也可断言 —— 谁往本包塞一个 `DEPLOYFIX_*_ALLOW_*`
// 或一次 `os.WriteFile` / `exec.Command`，这里当场红。
func TestNoGateAndNoDangerousPrimitive(t *testing.T) {
	dir := filepath.Dir(sourceFile(t))
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("列包文件失败：%v", err)
	}
	scanned := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		scanned++
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", path, err)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", path, err)
		}
		base := filepath.Base(path)
		ast.Inspect(parsed, func(node ast.Node) bool {
			switch item := node.(type) {
			case *ast.BasicLit:
				if item.Kind == token.STRING && strings.Contains(item.Value, "DEPLOYFIX_") {
					t.Errorf("%s 里出现了 `DEPLOYFIX_` 字面量（%s）—— 本层没有原语，"+
						"**一道闸门都不许造**（第 176 / 193 条）", base, item.Value)
				}
			case *ast.SelectorExpr:
				call := renderedSelector(item)
				if call == "" {
					return true
				}
				if _, ok := allowedCalls[call]; ok {
					return true
				}
				switch {
				case strings.HasPrefix(call, "os."), strings.HasPrefix(call, "exec."),
					strings.HasPrefix(call, "net."), strings.HasPrefix(call, "syscall."),
					strings.HasPrefix(call, "os/exec."):
					t.Errorf("%s 里出现了白名单外的调用 `%s` —— 先回答「它是哪一种危险原语」、"+
						"「闸门挂在哪」，再把它加进 allowedCalls", base, call)
				}
			case *ast.FuncDecl:
				if strings.HasPrefix(item.Name.Name, "Gate") ||
					strings.Contains(item.Name.Name, "Allow") {
					t.Errorf("%s 里出现了闸门形状的标识符 %s —— 本层没有原语可挂（假账）",
						base, item.Name.Name)
				}
			}
			return true
		})
	}
	if scanned < 6 {
		t.Fatalf("只扫到 %d 个非测试文件 —— 守卫自己的作用域错了", scanned)
	}
}

// renderedSelector 把 `os.ReadFile` / `syscall.Stdout` 折成 "包.名"（其它形状回空串）。
func renderedSelector(expr *ast.SelectorExpr) string {
	pkg, ok := expr.X.(*ast.Ident)
	if !ok {
		return ""
	}
	return pkg.Name + "." + expr.Sel.Name
}

// TestNoDangerousImports ③ 续：本包**不许** import 这些包（起子进程 / 出网 / 数据库 / 提权）。
func TestNoDangerousImports(t *testing.T) {
	forbidden := map[string]string{
		"os/exec":                           "起子进程",
		"net":                               "出网",
		"net/http":                          "出网",
		"database/sql":                      "数据库",
		"golang.org/x/sys/windows/registry": "改注册表",
	}
	for _, name := range uiImports(t) {
		if reason, bad := forbidden[name]; bad {
			t.Errorf("本包 import 了 %s（%s）—— 这一层没有那种原语（也没有对应的闸门）", name, reason)
		}
	}
}

// ── 生产实现那一面（真值：本机 locale / 真编解码器可得性）──────────────────────

// TestProductionTargetEncodingResolvesOnThisHost 生产 `TargetEncoding` **自己兜底**，
// 而且解析出来的名字本包必须认识（否则整层退化成全 `?`）。
func TestProductionTargetEncodingResolvesOnThisHost(t *testing.T) {
	deps := systemForTest(t)
	encoding := deps.TargetEncoding("stdout")
	if encoding == "" {
		t.Fatal("生产 TargetEncoding 回了空串 —— 兜底（utf-8）必须在这一层做完")
	}
	if kind, _ := ui.CanonicalEncoding(encoding); kind == ui.EncodingUnknown {
		t.Errorf("本机解析出来的编码 %q 本包不认识 ⇒ `can_encode` 会一律 false（全 `?`）", encoding)
	}
	if ui.TargetEncoding(deps, "stdout") != encoding {
		t.Error("`ui.TargetEncoding` 这一层又改了口径（它只该把空串兜成 utf-8）")
	}
}

// TestProductionCanEncodeTiers 真值喂三档：能编码 / 不可表示 / **编解码器不可用**。
func TestProductionCanEncodeTiers(t *testing.T) {
	deps := systemForTest(t)
	cases := []struct {
		text     string
		encoding string
		want     bool
		why      string
	}{
		{"状态 ✓", "utf-8", true, "UTF-8 什么都能表示"},
		{"abc", "ascii", true, "纯 ASCII"},
		{"状态", "ascii", false, "汉字不在 ASCII 里"},
		{"·", "latin-1", true, "U+00B7 在 Latin-1 里"},
		{"…", "latin-1", false, "U+2026 不在 Latin-1 里"},
		{"…", "cp1252", true, "CP1252 有 U+2026 的映射（0x85）"},
		{"✓", "cp1252", false, "U+2713 不在 CP1252 里"},
		{"abc", "x-no-such-codec", false, "**编解码器不可用**：连 ASCII 也 false（LookupError）"},
		{"", "x-no-such-codec", false, "空串也要先过 LookupError"},
	}
	for _, item := range cases {
		if got := deps.CanEncode(item.text, item.encoding); got != item.want {
			t.Errorf("CanEncode(%q, %q) = %v、期望 %v（%s）",
				item.text, item.encoding, got, item.want, item.why)
		}
	}
	// 平台自报：Windows 上要能问到真代码页；其它平台如实回"没有这个编解码器"。
	switch runtime.GOOS {
	case "windows":
		if !deps.CanEncode("状态", "cp936") {
			t.Error("Windows 上 cp936 必须能表示汉字（问的是 OS 的真代码页表）")
		}
		if deps.CanEncode("✓", "cp936") {
			t.Error("Windows 上 cp936 **不能**表示 ✓ —— 这就是 v0.24.0 那次事故的字符")
		}
	default:
		if deps.CanEncode("状态", "cp936") {
			t.Logf("（自报 SKIP 的那一档）%s 上 cp936 回 true？—— 本包不该在没有该编解码器时猜能编码",
				runtime.GOOS)
		}
	}
}

// TestSafeTextChainWithProductionDeps 真值喂降级链：utf-8 原样 / ascii 符号降级 + `?` /
// 编解码器不可用全 `?`。这三档**两平台一致**（不依赖 GBK）。
func TestSafeTextChainWithProductionDeps(t *testing.T) {
	deps := systemForTest(t)
	cases := []struct{ text, encoding, want string }{
		{"✓ 状态 ⚠", "utf-8", "✓ 状态 ⚠"},
		{"✓ 状态", "ascii", "OK ??"},
		{"✓ abc", "x-no-such-codec", "??????"},
		{"✓ abc", "", "✓ abc"}, // encoding 为空 ⇒ 本机的目标编码（utf-8 环境）⇒ 原样
	}
	for _, item := range cases {
		encoding := item.encoding
		if encoding == "" {
			if kind, _ := ui.CanonicalEncoding(deps.TargetEncoding("stdout")); kind != ui.EncodingUTF8 {
				t.Skipf("本机目标编码不是 UTF-8，跳过这一档（%s）", deps.TargetEncoding("stdout"))
			}
		}
		if got := ui.SafeText(deps, item.text, item.encoding); got != item.want {
			t.Errorf("SafeText(%q, %q) = %q、期望 %q", item.text, item.encoding, got, item.want)
		}
	}
}

// ── AST 小工具 ──────────────────────────────────────────────────────────────

func uiImports(t *testing.T) []string {
	t.Helper()
	dir := filepath.Dir(sourceFile(t))
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("列包文件失败：%v", err)
	}
	out := []string{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", path, err)
		}
		for _, item := range parsed.Imports {
			out = append(out, strings.Trim(item.Path.Value, `"`))
		}
	}
	return out
}

// uiPackageIdentifiers 列出全包**声明出来的**顶层标识符（类型 / 函数 / 常量 / 变量）。
func uiPackageIdentifiers(t *testing.T) []string {
	t.Helper()
	dir := filepath.Dir(sourceFile(t))
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("列包文件失败：%v", err)
	}
	out := []string{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", path, err)
		}
		for _, decl := range parsed.Decls {
			switch item := decl.(type) {
			case *ast.FuncDecl:
				out = append(out, item.Name.Name)
			case *ast.GenDecl:
				for _, spec := range item.Specs {
					switch typed := spec.(type) {
					case *ast.TypeSpec:
						out = append(out, typed.Name.Name)
					case *ast.ValueSpec:
						for _, name := range typed.Names {
							out = append(out, name.Name)
						}
					}
				}
			}
		}
	}
	return out
}

// sourceFile 返回本测试文件的路径（用它推算包目录）。
func sourceFile(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败：%v", err)
	}
	return filepath.Join(wd, "assembly_test.go")
}
