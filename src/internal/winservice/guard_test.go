package winservice

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// 这一份是**源码守卫**（`go/parser`，**只扫代码不扫注释**）—— 也就是 D4 的**结构面**。
//
// D4（提权步骤永不代跑）在本层是**结构性事实**：`ServicePlan.ElevatedSteps` 在整棵源码树里
// 只有一处被引用 —— `apply.go` 里那条 `append(result.Blocked, plan.ElevatedSteps...)`。
// 它从不被交给 `runner` / `writeFile` / `Deps.Run`。这条守卫就是"代码里不存在代跑那条路"
// 的机械证据（注释里写一百遍都不算）。
//
// 还有两条同族的结构断言：
//
//	① 不许出现 `sudo` / `runas` / `Start-Process -Verb RunAs` / `ShellExecute` 这类**代跑提权**
//	   的入口（连字符串都不许有 —— 有字符串就有下一步有人把它接上）；
//	② `Runner` / `Deps.Run` **没有 error 通道**（`testdata/golden/winservice/allowed_differences.json`
//	   里那条差异的断言点：参考实现里 runner 抛 OSError 会直接冒出 `apply_plan`，
//	   Go 侧折成 `(1, 文本)` —— 这是**有意的**，不是漏了）。

// packageSources 读本包的**生产**源码（排除 `_test.go`）。
func packageSources(t *testing.T) map[string]*ast.File {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位源码路径")
	}
	dir := filepath.Dir(file)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	out := map[string]*ast.File{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", name, err)
		}
		out[name] = parsed
	}
	if len(out) == 0 {
		t.Fatal("一个生产源码都没读到 —— 守卫失效了")
	}
	return out
}

// referencesElevated 判断一个表达式子树里有没有 `…ElevatedSteps`。
func referencesElevated(node ast.Node) bool {
	found := false
	ast.Inspect(node, func(inner ast.Node) bool {
		selector, ok := inner.(*ast.SelectorExpr)
		if ok && selector.Sel.Name == "ElevatedSteps" {
			found = true
			return false
		}
		return true
	})
	return found
}

// TestElevatedStepsAreNeverExecuted 是本轮的**核心守卫**（D4）：
//
//	① 任何 `CallExpr` 的实参里出现 `…ElevatedSteps` ⇒ 那个被调用的函数**必须**在那张
//	   "只许列出来 / 只许拼成文本"的白名单里（`append` / `argvList` / `Join` / `len` …）；
//	② 任何"执行原语"的调用（`X.Run(...)` / `run(...)` / `runner(...)`）的实参里
//	   都不许出现 `Elevated`。
//
// 白名单外的任何调用都算违规 —— 例如 `run(plan.ElevatedSteps[0])` 或
// `deps.Run(plan.ElevatedSteps[0], 120)` 会当场红。
func TestElevatedStepsAreNeverExecuted(t *testing.T) {
	allowed := map[string]bool{
		"append": true, "argvList": true, "Join": true, "JoinText": true,
		"stringList": true, "filesKeys": true, "len": true,
	}
	executed := []string{}
	offenders := []string{}
	for fileLine, parsed := range packageSources(t) {
		ast.Inspect(parsed, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			for _, argument := range call.Args {
				if !elevatedBeyondAllowedCall(argument, allowed) {
					continue
				}
				engineName := calledName(call.Fun)
				if !allowed[engineName] {
					offenders = append(offenders, fileLine+":"+position(call)+
						" 提权步骤被交给了 "+engineName+"（白名单外）")
					continue
				}
				// **只列出来**还要求落点是 `result.Blocked`：
				// `append(result.Ran, plan.ElevatedSteps...)` 同样是 append，却是 D4 违规。
				if engineName == "append" && !appendsToBlocked(call) {
					offenders = append(offenders, fileLine+":"+position(call)+
						" 提权步骤被 append 到了 Blocked 以外的地方（D4 违规）")
				}
			}
			if isExecutionPrimitive(call.Fun) {
				for _, argument := range call.Args {
					if referencesElevated(argument) || mentionsElevatedIdentifier(argument) {
						offenders = append(offenders,
							fileLine+":"+position(call)+" 执行原语拿到了提权相关的实参（D4 违规）")
					}
				}
				executed = append(executed, fileLine+":"+position(call))
			}
			return true
		})
	}
	if len(executed) == 0 {
		t.Fatal("一个执行原语都没找到 —— 守卫失效了（`run` / `runner` 应当还在 apply.go 里）")
	}
	if len(offenders) > 0 {
		t.Errorf("D4（提权步骤永不代跑）被破坏：\n  %s", strings.Join(offenders, "\n  "))
	}
}

// appendsToBlocked 判断一条 `append(X, …ElevatedSteps…)` 的落点是不是 `…Blocked`。
func appendsToBlocked(call *ast.CallExpr) bool {
	if len(call.Args) == 0 {
		return false
	}
	selector, ok := call.Args[0].(*ast.SelectorExpr)
	return ok && selector.Sel.Name == "Blocked"
}

// elevatedBeyondAllowedCall 判断一棵实参子树里有没有 `…ElevatedSteps`，
// **但不在白名单函数的内部继续往下看**（`argvList(p.ElevatedSteps)` 是"已经被
// 白名单函数包住了"，那一层由它自己的调用点负责）。
func elevatedBeyondAllowedCall(node ast.Node, allowed map[string]bool) bool {
	found := false
	var visit func(ast.Node) bool
	visit = func(inner ast.Node) bool {
		if found {
			return false
		}
		if call, ok := inner.(*ast.CallExpr); ok && allowed[calledName(call.Fun)] {
			return false // 白名单函数：它内部的引用由它自己那一层负责
		}
		if selector, ok := inner.(*ast.SelectorExpr); ok && selector.Sel.Name == "ElevatedSteps" {
			found = true
			return false
		}
		return true
	}
	ast.Inspect(node, visit)
	return found
}

// calledName 取被调用者的名字（`f(x)` → `f`；`p.M(x)` → `M`）。
func calledName(fun ast.Expr) string {
	switch typed := fun.(type) {
	case *ast.Ident:
		return typed.Name
	case *ast.SelectorExpr:
		return typed.Sel.Name
	}
	return "?"
}

func isExecutionPrimitive(fun ast.Expr) bool {
	switch typed := fun.(type) {
	case *ast.Ident:
		return typed.Name == "run" || typed.Name == "runner"
	case *ast.SelectorExpr:
		return typed.Sel.Name == "Run" || typed.Sel.Name == "runner"
	}
	return false
}

func mentionsElevatedIdentifier(node ast.Node) bool {
	found := false
	ast.Inspect(node, func(inner ast.Node) bool {
		ident, ok := inner.(*ast.Ident)
		if ok && strings.Contains(ident.Name, "Elevated") {
			found = true
			return false
		}
		return true
	})
	return found
}

// TestNoEscalationHelperIsCalled 是 D4 的第二半：**代码里不存在"代跑提权"的入口**。
//
// 连字符串都不许有：`sudo` / `runas` / `Start-Process … -Verb RunAs` / `ShellExecute` /
// `pkexec` / `gksudo`。本层唯一允许出现的提权相关字面量是**计划里的 argv**
// （`sc` / `schtasks` / `nssm`）—— 那是给用户复制的文本。
func TestNoEscalationHelperIsCalled(t *testing.T) {
	forbidden := []string{"sudo", "runas", "RunAs", "Start-Process", "ShellExecute",
		"pkexec", "gksudo", "Verb RunAs", "CreateProcessAsUser", "ShellExecuteEx"}
	for name, parsed := range packageSources(t) {
		ast.Inspect(parsed, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			value := literal.Value
			for _, needle := range forbidden {
				if strings.Contains(value, needle) {
					t.Errorf("%s:%s 出现代跑提权的入口字面量 %q：%s",
						name, position(literal), needle, value)
				}
			}
			return true
		})
	}
}

// TestRunnerAndProcRunHaveNoErrorChannel 钉住那条**已登记的差异**
// （`testdata/golden/winservice/allowed_differences.json` 的 `apply_step_raises`）：
//
// 参考实现里 runner 抛 OSError 会**直接冒出 `apply_plan`**；Go 的 `Runner` 是
// `func(argv []string) (int, string)`、`Deps.Run` 是 `func([]string, int) (int, string)`
// —— **都没有 error 通道**，起不来折成 `(1, 文本)`。硬加一个 error 通道就是给参考实现里
// 不存在的接缝发明判据（D29）。这条守卫保证"差异是**有意的**，而不是有人顺手补了一刀"。
func TestRunnerAndProcRunHaveNoErrorChannel(t *testing.T) {
	checked := 0
	for name, parsed := range packageSources(t) {
		ast.Inspect(parsed, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.TypeSpec:
				if typed.Name.Name != "Runner" {
					return true
				}
				signature, ok := typed.Type.(*ast.FuncType)
				if !ok {
					t.Errorf("%s: Runner 不再是函数类型", name)
					return true
				}
				checked++
				assertNoErrorResult(t, name, "Runner", signature)
			case *ast.StructType:
				for _, field := range typed.Fields.List {
					for _, fieldName := range field.Names {
						if fieldName.Name != "Run" {
							continue
						}
						signature, ok := field.Type.(*ast.FuncType)
						if !ok {
							continue
						}
						checked++
						assertNoErrorResult(t, name, "Deps.Run", signature)
					}
				}
			}
			return true
		})
	}
	if checked != 2 {
		t.Fatalf("应当恰好检查 Runner 与 Deps.Run 两处，实际 %d 处（守卫失效了）", checked)
	}
}

func assertNoErrorResult(t *testing.T, file string, what string, signature *ast.FuncType) {
	t.Helper()
	if signature.Results == nil {
		t.Errorf("%s: %s 没有返回值", file, what)
		return
	}
	for _, result := range signature.Results.List {
		if ident, ok := result.Type.(*ast.Ident); ok && ident.Name == "error" {
			t.Errorf("%s: %s 多了 error 通道 —— 与参考实现的接缝不同（见 allowed_differences.json）",
				file, what)
		}
	}
}

// ── 保序守卫（`CanonicalString` 会按键排序，值级金标看不见顺序）─────────────────

// TestPlanToDictKeepsDeclarationOrder `ServicePlan.ToDict()` 的键序 = 参考实现
// `to_dict()` 的**字面量顺序**（`json.dumps` 保插入序），`files` 内部也要保插入序。
func TestPlanToDictKeepsDeclarationOrder(t *testing.T) {
	plan := ServicePlan{Name: "web", Command: "cmd /c run.cmd", Mechanism: MechanismStartup,
		Reason: "（单测）", Files: pyjson.NewObject()}
	plan.Files.Set("first.cmd", "a")
	plan.Files.Set("second.cmd", "b")
	got := []string{}
	for _, field := range plan.ToDict().Fields() {
		got = append(got, field.Key)
	}
	want := []string{"name", "mechanism", "ok", "steps", "elevated_steps", "files",
		"removals", "requires_elevation", "manual", "reason", "workdir", "command"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("ServicePlan.ToDict 的键序漂了：\n  得到：%v\n  期望：%v", got, want)
	}
	files := []string{}
	for _, field := range filesObject(plan.Files).Fields() {
		files = append(files, field.Key)
	}
	if strings.Join(files, ",") != "first.cmd,second.cmd" {
		t.Errorf("files 的插入序被打乱了：%v", files)
	}
}

// TestResultToDictKeepsDeclarationOrder 同上（`ServiceResult.to_dict()`）。
func TestResultToDictKeepsDeclarationOrder(t *testing.T) {
	result := ServiceResult{Name: "web", Notes: []string{"n"}}
	got := []string{}
	for _, field := range result.ToDict().Fields() {
		got = append(got, field.Key)
	}
	want := []string{"name", "mechanism", "ok", "dry_run", "ran", "blocked", "wrote",
		"failed", "notes"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("ServiceResult.ToDict 的键序漂了：\n  得到：%v\n  期望：%v", got, want)
	}
}

func position(node ast.Node) string {
	if node == nil {
		return "?"
	}
	// 位置只用于**报错信息**（守卫的判据是"有没有"，不是"在哪一行"）——
	// 没有共用的 FileSet 时给一个稳定的序号就够了。
	return "offset=" + strconv.Itoa(int(node.Pos()))
}
