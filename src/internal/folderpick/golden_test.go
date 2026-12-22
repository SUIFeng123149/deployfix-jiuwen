package folderpick_test

// `folderpick` 金标重放（P3 第十三块）。
//
// 冻的是：**选择器 argv**（冻结产物那一支）、`choose_folder` 的**五条分支 + 两条异常**
// （逐字话术 —— 含"（请手动输入路径）"那句出路）、**只认最后一行** `{` 开头的 JSON、
// 细节文本**截断到 200 字符**、`str(path)` 的类型转换、`pick` 的**分支顺序**
// （没 GUI → 打不开 GUI → 选中/取消，两条都响亮）、`main` 的退出码与一行 JSON 的形状。
//
// **注入面与 regen.py 一一对应**：
//   - `choose_folder`：假 runner（`run(argv, timeout)` ⇒ `calls` 里 `{"run": [argv, timeout]}`
//     —— 与 regen 侧同构，逐字对账）；
//   - `pick` / `main`：**两侧不同构**（Python 在进程内用 tkinter、Go 起平台选择器命令）
//     ⇒ 这两维只比结果、`calls` 两侧都是空表（regen.py 文件头第 2 条已登记）。
//     本文件的映射口径：用例里的 `askdirectory` = **"选择器返回的那一行路径"**；
//     `tkinter: "missing"` = "PATH 上没有任何可用的选择器"；`tkinter: "tk_raises"` =
//     "选择器起不来（真起子进程就报错）"。
//
// `GateEnv` 在本层**不存在**（本层没有闸门）—— 生产闸门由 `assembly_test.go` 的
// `TestNoNewGateInThisLayer` 与真机验收 `acceptance/47` 单独钉。

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/folderpick"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
)

func TestGoldenFolderpick(t *testing.T) {
	const wantCases = 27 // 与 cases.json 对账（少一条 = 用例被静默丢掉）

	cases, expected, err := golden.Load("folderpick")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceFolderpickHome(cases)
	allowed, err := golden.LoadAllowed("folderpick")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runFolderpickCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenFolderpick(wantCanon, 1200), shortenFolderpick(gotCanon, 1200))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenFolderpick(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────

func replaceFolderpickHome(cases *pyjson.Object) *pyjson.Object {
	return replaceFolderpickObject(cases, 0)
}

func replaceFolderpickText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceFolderpickObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceFolderpickText(field.Key), replaceFolderpickAny(field.Value, depth+1))
	}
	return out
}

func replaceFolderpickAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceFolderpickText(typed)
	case *pyjson.Object:
		return replaceFolderpickObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceFolderpickAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────

func runFolderpickCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	// 每一条的形状照抄 regen 侧：`{"result": …, "calls": […]}`（`calls` 是**契约的一半** ——
	// 参考实现"起子进程"的顺序与实参逐字冻在里面）。
	switch fn := golden.Str(c, "fn"); fn {
	case "picker_command":
		return pyjson.NewObjectFrom(
			pyjson.F("result", stringsToAnyValues(depsForGolden().PickerCommand(
				golden.Str(c, "initial")))),
			pyjson.F("calls", []any{}))

	case "choose_folder":
		recorder := &goldenRunner{case_: c}
		deps := depsForGolden()
		deps.Run = recorder.run
		timeout := int(golden.Int(c, "timeout"))
		if timeout == 0 {
			timeout = folderpick.DefaultTimeout
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", deps.ChooseFolder(golden.Str(c, "initial"), timeout)),
			pyjson.F("calls", recorder.calls()))

	case "pick":
		return pyjson.NewObjectFrom(
			pyjson.F("result", folderpickPickResult(t, c)),
			pyjson.F("calls", []any{}))

	case "main":
		return pyjson.NewObjectFrom(
			pyjson.F("result", folderpickMainResult(t, c)),
			pyjson.F("calls", []any{}))

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

// depsForGolden 是重放用的注入面：`SelfExe` 固定成 `<EXE>`（regen 侧把 `sys.executable`
// 掩码成同一个字面量），`LookPath` 由每条用例自己决定。
func depsForGolden() folderpick.Deps {
	return folderpick.Deps{
		GOOS:     "linux",
		SelfExe:  func() string { return "<EXE>" },
		LookPath: func(string) (string, bool) { return "", false },
		Run:      func([]string, proc.Options) (*proc.Result, error) { return &proc.Result{}, nil },
	}
}

// goldenRunner 复刻 regen 侧的假 runner：`run` 记 `{"run": [argv, timeout]}`，
// 并按用例的 `run` / `raise` 决定返回什么。**真起子进程的那条路由 `folderpick_test.go` 钉**。
type goldenRunner struct {
	case_ *pyjson.Object
	ran   []*pyjson.Object
}

func (g *goldenRunner) run(argv []string, opts proc.Options) (*proc.Result, error) {
	seconds := int(opts.Timeout / time.Second)
	g.ran = append(g.ran, pyjson.NewObjectFrom(
		pyjson.F("run", []any{stringsToAnyValues(argv), seconds})))
	switch golden.Str(g.case_, "raise") {
	case "timeout":
		return nil, timeError(opts.Timeout)
	case "oserror":
		return nil, &goldenOSError{}
	}
	stdout, stderr, rc := "", "", 0
	if run := golden.Obj(golden.Value(g.case_, "run")); run != nil {
		stdout, stderr, rc = golden.Str(run, "stdout"), golden.Str(run, "stderr"),
			int(golden.Int(run, "rc"))
		if repeat := golden.Arr(run, "stdout_repeat"); len(repeat) == 2 {
			if char, ok := repeat[0].(string); ok {
				stdout = strings.Repeat(char, asCount(repeat[1]))
			}
		}
	}
	return &proc.Result{Args: argv, Stdout: stdout, Stderr: stderr, ReturnCode: rc}, nil
}

// asCount 把金标里的计数取成 int（`json.Number` / float64 都认）。
func asCount(value any) int {
	switch item := value.(type) {
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number)
		}
	}
	return 0
}

func (g *goldenRunner) calls() []any {
	out := make([]any, 0, len(g.ran))
	for _, item := range g.ran {
		out = append(out, item)
	}
	return out
}

// timeError 造一个 `errors.Is(err, proc.ErrTimeout)` 为真的 error（`proc.RunText` 的形状）。
func timeError(timeout time.Duration) error {
	return &timeoutError{timeout: timeout}
}

type timeoutError struct{ timeout time.Duration }

func (e *timeoutError) Error() string { return "子进程超时（" + e.timeout.String() + "）" }
func (e *timeoutError) Unwrap() error { return proc.ErrTimeout }

// goldenOSError 是"起不来"那一档：`PyTypeName()` 就是 Python 的 `OSError`
// （regen 侧抛的也是 `OSError("boom")`）—— 这是**注入点把名字带进契约**的唯一一处。
type goldenOSError struct{}

func (e *goldenOSError) Error() string      { return "boom" }
func (e *goldenOSError) PyTypeName() string { return "OSError" }

// folderpickPickResult 把 `pick` 那一维的用例翻译成本层的注入面（见文件头那段映射口径）。
func folderpickPickResult(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	deps := depsForGolden()
	applyPickerCase(c, &deps)
	chosen, err := deps.Pick(golden.Str(c, "initial"))
	if err != nil {
		return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	return chosen
}

// folderpickMainResult 跑一次 `Main`，把输出折成"rc + 键集/正文"的形状（regen 侧同款）。
func folderpickMainResult(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	argv := []string{}
	for _, item := range golden.Arr(c, "argv") {
		if text, ok := item.(string); ok {
			argv = append(argv, text)
		}
	}
	deps := depsForGolden()
	applyPickerCase(c, &deps)
	buffer := &strings.Builder{}
	code := deps.Main(argv, buffer)
	line := buffer.String()
	decoded, err := pyjson.Decode([]byte(line))
	if err != nil {
		return pyjson.NewObjectFrom(pyjson.F("rc", code), pyjson.F("text", line))
	}
	table, _ := decoded.(*pyjson.Object)
	keys := []any{}
	if table != nil {
		for _, field := range table.Fields() {
			keys = append(keys, field.Key)
		}
	}
	if len(keys) == 1 && keys[0] == "error" {
		return pyjson.NewObjectFrom(pyjson.F("rc", code), pyjson.F("keys", keys))
	}
	return pyjson.NewObjectFrom(pyjson.F("rc", code), pyjson.F("text", line))
}

// applyPickerCase 把 `tkinter` / `askdirectory` 两个用例字段翻译成注入面（见文件头的映射口径）。
func applyPickerCase(c *pyjson.Object, deps *folderpick.Deps) {
	switch golden.Str(c, "tkinter") {
	case "missing":
		// PATH 上没有任何可用的选择器（参考侧是 `import tkinter` 失败）。
		deps.LookPath = func(string) (string, bool) { return "", false }
	case "tk_raises":
		// 选择器起不来（参考侧是 `tk.Tk()` 抛）。
		deps.LookPath = func(name string) (string, bool) { return "/usr/bin/" + name, true }
		deps.Run = func([]string, proc.Options) (*proc.Result, error) {
			return nil, errors.New("no display")
		}
	default:
		deps.LookPath = func(name string) (string, bool) { return "/usr/bin/" + name, true }
		path := golden.Str(c, "askdirectory")
		deps.Run = func([]string, proc.Options) (*proc.Result, error) {
			// 平台选择器打一行路径（zenity/osascript/powershell 都是这个形状）。
			return &proc.Result{Stdout: path + "\n"}, nil
		}
	}
}

func stringsToAnyValues(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}
