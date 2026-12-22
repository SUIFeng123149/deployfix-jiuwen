package assemblyguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// repoRoot 从 `internal/assemblyguard` 往上两级拿仓库根。
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(dir, "..", ".."))
}

// ctorSite 是一个"生产装配构造函数"的落点。
type ctorSite struct {
	pkg          string // internal/agent
	name         string // System
	retType      string // Deps
	file         string // internal/agent/system.go（相对仓库根）
	line         int
	callsRequire bool
}

// scanAssemblyConstructors 扫 `internal/**` 的生产源码，返回
//
//	ctors —— 每个导出的零参构造函数（只保留"返回类型声明了 Require()"的那一档，即装配面）
//	hasRequire —— 包 → 类型名 → 是否声明了 Require() 方法（守卫的落点判据靠它）
//
// 「装配构造函数」的**定义**就写在这里（本轮口径，逐字可核）：
//
//	导出、函数名里含 `System`（`System` / `RollbackSystem` / `HarvestSystem` /
//	`SnapshotSystem` / `AnalyzerSystem` / `RegisterSystem` / `SystemBuild` / …—— 本仓库的
//	既有命名约定）、返回**恰好一个**命名结构体类型 T，且 **T 声明了 `Require()` 方法**。
//
// 为什么口径是"名字含 System"而不是"零参"：实测本仓库的生产构造**大多带一个 options
// 结构**（`func System(opts SystemOptions) Deps`、`func HarvestSystem(opts kb.SystemOptions) HarvestDeps`），
// 按"零参"筛会把它们**全部漏掉**（第一版口径就漏了 30/33 —— 只剩 3 个，反向守卫当场把它
// 顶红，这正是"样本量不许缩水"那条兜底的价值）。参数一律允许：判据要的是
// "**构造函数把 Require 接上了**"，不是它的入参形状。
func scanAssemblyConstructors(t *testing.T) ([]ctorSite, map[string]map[string]bool) {
	t.Helper()
	root := repoRoot(t)
	internal := filepath.Join(root, "internal")
	fset := token.NewFileSet()

	type pkgFiles struct{ prod, tests map[string]*ast.File }
	pkgs := map[string]*pkgFiles{}

	err := filepath.WalkDir(internal, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, perr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if perr != nil {
			t.Fatalf("解析 %s 失败：%v", path, perr)
		}
		rel, _ := filepath.Rel(root, path)
		pkgRel := filepath.ToSlash(filepath.Dir(rel))
		pf := pkgs[pkgRel]
		if pf == nil {
			pf = &pkgFiles{prod: map[string]*ast.File{}, tests: map[string]*ast.File{}}
			pkgs[pkgRel] = pf
		}
		if strings.HasSuffix(path, "_test.go") {
			pf.tests[filepath.ToSlash(rel)] = file
		} else {
			pf.prod[filepath.ToSlash(rel)] = file
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 internal/** 失败：%v", err)
	}

	hasRequire := map[string]map[string]bool{}
	ctors := []ctorSite{}
	for pkgRel, pf := range pkgs {
		types := map[string]bool{}
		for _, file := range pf.prod {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv == nil || fn.Name.Name != "Require" {
					continue
				}
				if name := recvTypeName(fn.Recv); name != "" {
					types[name] = true
				}
			}
		}
		if len(types) == 0 {
			continue
		}
		hasRequire[pkgRel] = types

		for rel, file := range pf.prod {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || !fn.Name.IsExported() {
					continue
				}
				if !strings.Contains(fn.Name.Name, "System") {
					continue // 本仓库的装配构造函数命名约定（见上面的定义）
				}
				results := resultTypeNames(fn.Type)
				if len(results) != 1 || !types[results[0]] {
					continue // 不是装配面（返回的不是带 Require() 的类型）
				}
				ctors = append(ctors, ctorSite{
					pkg: pkgRel, name: fn.Name.Name, retType: results[0],
					file: rel, line: fset.Position(fn.Pos()).Line,
					callsRequire: bodyCallsRequire(fn),
				})
			}
		}
	}
	sort.Slice(ctors, func(i, j int) bool {
		if ctors[i].pkg != ctors[j].pkg {
			return ctors[i].pkg < ctors[j].pkg
		}
		return ctors[i].name < ctors[j].name
	})
	return ctors, hasRequire
}

// bodyCallsRequire 判"这个函数的**函数体里真的调了** `Require`"。
//
// 判据落在 `*ast.CallExpr` 的 `Fun` 上（`x.Require()` / `Require()`）——
// **不是**"文件里出现过 Require 这个词"（`go-lessons.md` 第 214 条：名字级判据会被同名
// 滥用绕过；注释里写一句 `// 这里本该调 Require()` 也不许过）。
func bodyCallsRequire(fn *ast.FuncDecl) bool {
	found := false
	if fn.Body == nil {
		return false
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.SelectorExpr:
			if fun.Sel.Name == "Require" {
				found = true
			}
		case *ast.Ident:
			if fun.Name == "Require" {
				found = true
			}
		}
		return true
	})
	return found
}

// TestAssemblyConstructorsCallRequire 是**结构面守卫 R1**（本轨的关键交付）。
//
// 规则：`internal/**` 里每个**导出的装配构造函数**（定义见 scanAssemblyConstructors）
// 必须在自己的函数体里**真的调** `Require()`；否则必须登记在 `Exceptions` 里并写明理由。
//
// 为什么这条能防住本轨那一类根因：folderpick 的漏洞不是"某一句话术算错"，而是
// "**装配漏了一块而没有任何东西看得见**" —— 构造函数不调 `Require()`，包里又没有测试对它的
// 产物调 `Require()`，于是把 `LookPath` 整个丢掉之后 `go test` 全绿（实测）。有了这条，
// 那一刀落下去时 **AST 守卫当场红**。
func TestAssemblyConstructorsCallRequire(t *testing.T) {
	ctors, hasRequire := scanAssemblyConstructors(t)

	// 例外表建索引，并逐条**判到落点**（go-lessons 第 214 条）。
	exempt := map[string]Exception{}
	for _, e := range Exceptions {
		key := e.Package + "." + e.Constructor
		if e.Reason == "" {
			t.Errorf("例外表条目 %s 没有写理由 —— 例外必须是「被写下来的决定」（go-lessons 第 214 条的落点要求）", key)
		}
		if _, dup := exempt[key]; dup {
			t.Errorf("例外表里 %s 重复登记", key)
		}
		exempt[key] = e

		match := filterCtors(ctors, e.Package, e.Constructor)
		if len(match) == 0 {
			t.Errorf("例外表条目 %s 落点不存在（`%s` 里没有导出的零参构造函数 `%s`，"+
				"或它的返回类型没有 Require() 方法）—— 例外表过期了，请删掉或改对",
				key, e.Package, e.Constructor)
			continue
		}
		if !hasRequire[e.Package][match[0].retType] {
			t.Errorf("例外表条目 %s 的理由不成立：%s 没有 Require() 方法 —— "+
				"那不是「可以不调」，而是「类型缺 Require」（另一档问题，不该混进这张表）",
				key, match[0].retType)
		}
		if match[0].callsRequire {
			t.Errorf("例外表条目 %s 已经过期：%s:%d 的 %s() 现在**调了** Require() —— "+
				"请从 Exceptions 里删掉这一条（例外表不许腐坏成免责清单）",
				key, match[0].file, match[0].line, match[0].name)
		}
	}

	// 正面判据：每个装配构造函数要么真调 Require()、要么在例外表里。
	violations := []string{}
	for _, c := range ctors {
		key := c.pkg + "." + c.name
		if c.callsRequire {
			continue
		}
		if _, ok := exempt[key]; ok {
			continue
		}
		violations = append(violations, fmt.Sprintf(
			"%s:%d  %s() → %s  **函数体里没调 Require()**（缺一块装配时没有任何东西会响）",
			c.file, c.line, c.name, c.retType))
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Errorf("这些生产装配构造函数没有把 `Require()` 接上，也没有登记进 Exceptions：\n  %s\n"+
			"（修法：照 `internal/kb/system.go` 的既有写法在函数体里 `deps = deps.Require()` / "+
			"`deps.Require()`；确有理由不调的，写进 `internal/assemblyguard/exceptions.go` 并写明理由）",
			strings.Join(violations, "\n  "))
	}

	// 反向守卫：装配面的**样本量**不许悄悄缩水（否则"零违规"可以靠"一个都没扫到"换来）。
	if len(ctors) < 25 {
		t.Errorf("只扫到 %d 个装配构造函数 —— 判据形状变了（扫描口径或目录结构被动过），"+
			"不是装配面真的少了这么多", len(ctors))
	}
	t.Logf("R1 扫描：%d 个装配构造函数，其中 %d 个自己调了 Require()，例外 %d 条",
		len(ctors), countCalling(ctors), len(Exceptions))
}

// TestAssemblyGuardsUseRealNilJudge 是**结构面守卫 R2**：掐死本轨那一类判据的复发路径。
//
// `internal/**` 的测试里**不许再出现** `x.value == nil`。理由（本轨实测）：
// 把注入点装进 `any` 之后再判 `== nil` **恒假** —— 它要么是"从来没有真判过"的假判据
// （192 个注入点全是），要么是"清单本身写错了"的死保险（`internal/llm` 那一处）。
// 两种都不该留在树里；真判据走 `assemblyguard.InjectionMissing`。
//
// 判据落在 `*ast.BinaryExpr`（`==`）的两个操作数上：一边是 `.value` 选择子、另一边是 `nil`
// 标识符 —— **只扫测试源码**（生产代码里的 `value == nil` 是另一件事，不在本守卫范围）。
func TestAssemblyGuardsUseRealNilJudge(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	offenders := []string{}

	// 豁免表（跨轨归属）——逐条**判到落点**：条目说的那个文件里必须**真的还有**那行恒假判据。
	// 有人修掉了 / 文件没了 ⇒ 条目过期 ⇒ 守卫红（例外表不许腐坏成免责清单）。
	exempt := map[string]bool{}
	for _, e := range NilJudgeExceptions {
		if e.Reason == "" {
			t.Errorf("R2 豁免条目 %s 没写理由", e.File)
		}
		if exempt[e.File] {
			t.Errorf("R2 豁免表里 %s 重复登记", e.File)
		}
		exempt[e.File] = true
		if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(e.File))); statErr != nil {
			t.Errorf("R2 豁免条目 %s 落点不存在：%v —— 请删掉这一条", e.File, statErr)
		}
	}
	exemptSeen := map[string]bool{}

	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			t.Fatalf("解析 %s 失败：%v", path, perr)
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		ast.Inspect(file, func(n ast.Node) bool {
			binary, ok := n.(*ast.BinaryExpr)
			if !ok || binary.Op != token.EQL {
				return true
			}
			if !isNilSelectorCompare(binary) {
				return true
			}
			if exempt[rel] {
				exemptSeen[rel] = true
				return true
			}
			offenders = append(offenders, fmt.Sprintf("%s:%d  %s",
				rel, fset.Position(binary.Pos()).Line, renderBinary(binary)))
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 internal/** 失败：%v", err)
	}
	for file := range exempt {
		if !exemptSeen[file] {
			t.Errorf("R2 豁免条目 %s 已经过期：那个文件里再也找不到 `x.value == nil` —— "+
				"请从 NilJudgeExceptions 里删掉这一条", file)
		}
	}
	if len(offenders) > 0 {
		sort.Strings(offenders)
		t.Errorf("这些装配守卫还在用「装箱进 any 再判 == nil」的恒假判据：\n  %s\n"+
			"（第 69 / 80 / 182 条：值类型装箱成接口后 `== nil` 永远为假。改用 "+
			"`assemblyguard.InjectionMissing(v)`；不可 nil 的 Kind（`string` / `bool` / 数值 / 具体 struct）"+
			"**静态**判不了，要把它移出「逐项非 nil」表并改成零值判据 —— 运行时 `reflect` 看到的是"+
			"**动态**类型，接口装具体实现会误报，别拿它当静态判据）",
			strings.Join(offenders, "\n  "))
	}
}

func isNilSelectorCompare(binary *ast.BinaryExpr) bool {
	sel, other, ok := splitCompare(binary)
	if !ok {
		return false
	}
	if sel.Sel.Name != "value" {
		return false
	}
	ident, ok := other.(*ast.Ident)
	return ok && ident.Name == "nil"
}

func splitCompare(binary *ast.BinaryExpr) (*ast.SelectorExpr, ast.Expr, bool) {
	if sel, ok := binary.X.(*ast.SelectorExpr); ok {
		return sel, binary.Y, true
	}
	if sel, ok := binary.Y.(*ast.SelectorExpr); ok {
		return sel, binary.X, true
	}
	return nil, nil, false
}

func renderBinary(binary *ast.BinaryExpr) string {
	side := func(e ast.Expr) string {
		switch t := e.(type) {
		case *ast.Ident:
			return t.Name
		case *ast.SelectorExpr:
			if x, ok := t.X.(*ast.Ident); ok {
				return x.Name + "." + t.Sel.Name
			}
			return "?." + t.Sel.Name
		}
		return "?"
	}
	return side(binary.X) + " == " + side(binary.Y)
}

func countCalling(ctors []ctorSite) int {
	n := 0
	for _, c := range ctors {
		if c.callsRequire {
			n++
		}
	}
	return n
}

func filterCtors(ctors []ctorSite, pkg, name string) []ctorSite {
	out := []ctorSite{}
	for _, c := range ctors {
		if c.pkg == pkg && c.name == name {
			out = append(out, c)
		}
	}
	return out
}

func recvTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	switch t := recv.List[0].Type.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

func resultTypeNames(ft *ast.FuncType) []string {
	out := []string{}
	if ft.Results == nil {
		return out
	}
	for _, field := range ft.Results.List {
		switch t := field.Type.(type) {
		case *ast.Ident:
			out = append(out, t.Name)
		case *ast.StarExpr:
			if id, ok := t.X.(*ast.Ident); ok {
				out = append(out, id.Name)
			}
		}
	}
	return out
}

// R3：**`RunText` 的接线不许回头调 `winhost.RunWindows`** —— 那是"自咬尾"的互递归。
//
// 为什么 R1/R2 管不到这一档：R1 判的是"构造函数调没调 `Require()`"、R2 判的是"测试里的
// nil 判据"，两者都看不见"接线的**语义**"。这次真机栈溢出（2026-09-23，证据
// `_scratch/round_batch16/win_crash/`）正是语义错：`winhost.RunWindows` 在解析出 exe 之后
// **回调 `deps.RunText`**（`winhost.go:225`），而 `RunText` 的接线里又去调 `RunWindows`
// ⇒ 两边互调，栈涨到 1 GB 上限后 `fatal error: stack overflow`（**整个进程死**）。
// 真机后果：Windows 上只要有人问环境指纹 / `/api/v1/capabilities`，客户端壳与引擎**双双崩**。
//
// 判据落在**函数字面量的函数体**上（不是"文件里出现过这个词"—— 第 214 条：名字级白名单
// 会被同名滥用绕过），并且**要求样本量 ≥ 1**（第 224 条：模式消失时这条守卫会假绿）。
// 行为面另有一条"真跑一次生产装配"的判据：
// `internal/envfingerprint/system_winhost_internal_test.go`。
func TestRunTextWiringDoesNotReenterItsSeam(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	sites := 0
	offenders := []string{}

	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			t.Fatalf("解析 %s 失败：%v", path, perr)
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		for _, lit := range runTextFuncLits(file) {
			sites++
			if callsRunWindows(lit) {
				offenders = append(offenders, fmt.Sprintf("%s:%d", rel,
					fset.Position(lit.Pos()).Line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 internal/** 失败：%v", err)
	}
	if sites == 0 {
		t.Fatal("一条 `RunText` 的函数字面量接线都没扫到 —— 这条守卫已经空转" +
			"（字段改名了？还是接线换成了命名函数？改口径之前先确认它还在判东西）")
	}
	if len(offenders) > 0 {
		sort.Strings(offenders)
		t.Errorf("这些 `RunText` 接线会自咬尾（互递归 ⇒ 栈溢出，整个进程死）：\n  %s\n"+
			"（闸门之后要委派的是**原语**：先 `runText := deps.RunText` 再调它；"+
			"解析 exe 那一层由 `winhost.ListenPorts` / `MemoryMB` 这类调用方自己走 —— "+
			"参考实现的 `winhost.run_text` 也只有「闸门 + 真跑一次」这两步）",
			strings.Join(offenders, "\n  "))
	}
}

// runTextFuncLits 找出"把 func 字面量接到 `RunText` 上"的那些落点：
// `x.RunText = func(…) {…}`（赋值）与 `RunText: func(…) {…}`（复合字面量）。
func runTextFuncLits(file *ast.File) []*ast.FuncLit {
	out := []*ast.FuncLit{}
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.AssignStmt:
			for index, lhs := range node.Lhs {
				selector, ok := lhs.(*ast.SelectorExpr)
				if !ok || selector.Sel.Name != "RunText" || index >= len(node.Rhs) {
					continue
				}
				if lit, ok := node.Rhs[index].(*ast.FuncLit); ok {
					out = append(out, lit)
				}
			}
		case *ast.KeyValueExpr:
			key, ok := node.Key.(*ast.Ident)
			if !ok || key.Name != "RunText" {
				return true
			}
			if lit, ok := node.Value.(*ast.FuncLit); ok {
				out = append(out, lit)
			}
		}
		return true
	})
	return out
}

// callsRunWindows 报告这个函数字面量体里有没有 `winhost.RunWindows(...)`。
func callsRunWindows(lit *ast.FuncLit) bool {
	found := false
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "RunWindows" {
			return true
		}
		if ident, ok := selector.X.(*ast.Ident); ok && ident.Name == "winhost" {
			found = true
		}
		return true
	})
	return found
}
