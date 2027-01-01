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
	return "offset=" + strconv.Itoa(int(node.Pos()))
}
