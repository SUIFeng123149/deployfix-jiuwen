package eval_test

import (
	"reflect"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/eval"
)

// 装配守卫（每个新包必须的两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺一个原语 = 那一步悄悄不做，而调用方以为做了），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"。
//
// `internal/eval` 的 **22 个**注入点（与 `Deps` 的字段一一对应）：
//
//	FS / Run / RunWindows / ListenPort / Now / Sleep / NativeWindows / KillPID / SignalPID /
//	ListenersWithPID / PrepareProject / CollectEnv / NewStore / NewSnapshot / NewRunIO /
//	NewEvents / NewToolContext / NewGateway / BuildRegistry / RunAgent / ResolveCompose / GateEnv
func evalSystemForTest() eval.Deps {
	return eval.System(eval.SystemOptions{GateEnv: func(string) string { return "" }})
}

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
//
// ⚠ **每一项都直接判自己的字段**，一处 `any` 中转都没有：这些字段的静态类型大多是函数类型，
// 装箱进 `any` 之后 `== nil` **恒假**（`go-lessons` 第 69 / 222 条）—— 那会让这条守卫
// 退化成"永远绿的摆设"，而且 R2 结构面守卫（`x.value == nil`）也专门掐死那种写法。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := evalSystemForTest()
	checks := []struct {
		name    string
		missing bool
	}{
		{"FS", system.FS == nil},
		{"Run", system.Run == nil},
		{"RunWindows", system.RunWindows == nil},
		{"ListenPort", system.ListenPort == nil},
		{"Now", system.Now == nil},
		{"Sleep", system.Sleep == nil},
		{"NativeWindows", system.NativeWindows == nil},
		{"KillPID", system.KillPID == nil},
		{"SignalPID", system.SignalPID == nil},
		{"ListenersWithPID", system.ListenersWithPID == nil},
		{"PrepareProject", system.PrepareProject == nil},
		{"CollectEnv", system.CollectEnv == nil},
		{"NewStore", system.NewStore == nil},
		{"NewSnapshot", system.NewSnapshot == nil},
		{"NewRunIO", system.NewRunIO == nil},
		{"NewEvents", system.NewEvents == nil},
		{"NewToolContext", system.NewToolContext == nil},
		{"NewGateway", system.NewGateway == nil},
		{"BuildRegistry", system.BuildRegistry == nil},
		{"RunAgent", system.RunAgent == nil},
		{"ResolveCompose", system.ResolveCompose == nil},
		{"GateEnv", system.GateEnv == nil},
	}
	if len(checks) != eval.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), eval.InjectionPointCount())
	}
	for _, check := range checks {
		if check.missing {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestInjectionPointCountMatchesStruct 是**清单自己的锚**：`Deps` 的函数字段数必须等于
// `InjectionPointCount`（`reflect` 按结构现算 —— "加了钩子忘了改那个数"当场红）。
func TestInjectionPointCountMatchesStruct(t *testing.T) {
	fields := reflectNilableFields(t, eval.Deps{})
	if len(fields) != eval.InjectionPointCount() {
		t.Fatalf("Deps 的可 nil 字段有 %d 个（%v），包自报 %d 个",
			len(fields), fields, eval.InjectionPointCount())
	}
	want := []string{"FS", "Run", "RunWindows", "ListenPort", "Now", "Sleep", "NativeWindows",
		"KillPID", "SignalPID", "ListenersWithPID", "PrepareProject", "CollectEnv", "NewStore",
		"NewSnapshot", "NewRunIO", "NewEvents", "NewToolContext", "NewGateway", "BuildRegistry",
		"RunAgent", "ResolveCompose", "GateEnv"}
	if strings.Join(fields, ",") != strings.Join(want, ",") {
		t.Errorf("注入点清单与装配守卫那张表不一致：\n  结构: %v\n  表里: %v", fields, want)
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := evalSystemForTest()
	drops := []struct {
		name string
		drop func(d *eval.Deps)
	}{
		{"FS", func(d *eval.Deps) { d.FS = nil }},
		{"Run", func(d *eval.Deps) { d.Run = nil }},
		{"RunWindows", func(d *eval.Deps) { d.RunWindows = nil }},
		{"ListenPort", func(d *eval.Deps) { d.ListenPort = nil }},
		{"Now", func(d *eval.Deps) { d.Now = nil }},
		{"Sleep", func(d *eval.Deps) { d.Sleep = nil }},
		{"NativeWindows", func(d *eval.Deps) { d.NativeWindows = nil }},
		{"KillPID", func(d *eval.Deps) { d.KillPID = nil }},
		{"SignalPID", func(d *eval.Deps) { d.SignalPID = nil }},
		{"ListenersWithPID", func(d *eval.Deps) { d.ListenersWithPID = nil }},
		{"PrepareProject", func(d *eval.Deps) { d.PrepareProject = nil }},
		{"CollectEnv", func(d *eval.Deps) { d.CollectEnv = nil }},
		{"NewStore", func(d *eval.Deps) { d.NewStore = nil }},
		{"NewSnapshot", func(d *eval.Deps) { d.NewSnapshot = nil }},
		{"NewRunIO", func(d *eval.Deps) { d.NewRunIO = nil }},
		{"NewEvents", func(d *eval.Deps) { d.NewEvents = nil }},
		{"NewToolContext", func(d *eval.Deps) { d.NewToolContext = nil }},
		{"NewGateway", func(d *eval.Deps) { d.NewGateway = nil }},
		{"BuildRegistry", func(d *eval.Deps) { d.BuildRegistry = nil }},
		{"RunAgent", func(d *eval.Deps) { d.RunAgent = nil }},
		{"ResolveCompose", func(d *eval.Deps) { d.ResolveCompose = nil }},
		{"GateEnv", func(d *eval.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != eval.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), eval.InjectionPointCount())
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

// ── 闸门守卫（本层**新增两道**、复用一道）────────────────────────────────────
//
// ① 闸门名属于家族（`DEPLOYFIX_*_ALLOW_*`）；
// ② 与**既有每一道**都不同名 —— 撞名 = 两道闸门联动，用户开一道连带开了另一道；
// ③ 闸门关着的错误文案必须**点名环境变量**，措辞是"这一步没做"（不是"试过了但失败"）；
// ④ 闸门关着时**零落痕**（三个哨兵恒 0），且哨兵在真起进程 / 真占端口 / 真写盘**之前** +1；
// ⑤ 闸门**开着**时走的是真原语（证明闸门不是写死的）。
//
// 既有的闸门名（2026-09-22 用
// `grep -rho "DEPLOYFIX[A-Z0-9_]*" internal/ --include=*.go | sort -u` 实测抄下来的
// **28 道**；`acceptance/56` 会把这一份按源码树**现算一遍**，那是不会腐坏的那一半判据）。
var existingGateNames = []string{
	"DEPLOYFIX_AGENT_ALLOW_WRITE",
	"DEPLOYFIX_CAPS_ALLOW_CONTAINER",
	"DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP",
	"DEPLOYFIX_DEPS_ALLOW_WRITE",
	"DEPLOYFIX_ENGINE_ALLOW_NETWORK",
	"DEPLOYFIX_ENGINE_ALLOW_WRITE",
	"DEPLOYFIX_INSTALL_ALLOW_WRITE",
	"DEPLOYFIX_INTAKE_ALLOW_CLONE",
	"DEPLOYFIX_INTAKE_ALLOW_LLM",
	"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
	"DEPLOYFIX_KB_ALLOW_NETWORK",
	"DEPLOYFIX_KB_ALLOW_WRITE",
	"DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK",
	"DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE",
	"DEPLOYFIX_LLM_ALLOW_NETWORK",
	"DEPLOYFIX_PACKAGING_ALLOW_WRITE",
	"DEPLOYFIX_RELEASE_ALLOW_NETWORK",
	"DEPLOYFIX_RELEASE_ALLOW_WRITE",
	"DEPLOYFIX_SELFCHECK_ALLOW_NETWORK",
	"DEPLOYFIX_SELFCHECK_ALLOW_WRITE",
	"DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE",
	"DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL",
	"DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE",
	"DEPLOYFIX_TOOLS_ALLOW_NETWORK",
	"DEPLOYFIX_VERIFY_ALLOW_NETWORK",
	"DEPLOYFIX_WININSTALL_ALLOW_REGISTRY",
	"DEPLOYFIX_WININSTALL_ALLOW_WRITE",
	"DEPLOYFIX_WINSERVICE_ALLOW_WRITE",
}

// TestGateNamesAreNewAndFamilyShaped ① 家族 + ② 不撞名 + 复用那道**逐字节同名**。
func TestGateNamesAreNewAndFamilyShaped(t *testing.T) {
	newGates := eval.NewGateNames()
	if len(newGates) != 2 {
		t.Fatalf("本层新增的闸门数变了：%d（期望 2）", len(newGates))
	}
	reused := ""
	for _, name := range eval.GateNames() {
		if !strings.HasPrefix(name, "DEPLOYFIX_EVAL_ALLOW_") {
			reused = name
		}
	}
	if reused != "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS" {
		t.Errorf("复用的那道闸门不是子进程闸门（逐字节同名）：%q", reused)
	}
	for _, name := range newGates {
		if !strings.HasPrefix(name, "DEPLOYFIX_EVAL_ALLOW_") {
			t.Errorf("闸门名不在家族里：%s（口径：DEPLOYFIX_*_ALLOW_*）", name)
		}
		for _, existing := range existingGateNames {
			if existing == name {
				t.Errorf("闸门名与既有的一道**撞名**了：%s（撞名 = 两道联动，用户开一道连带开了另一道）", name)
			}
		}
	}
	if len(eval.GateNames()) != len(newGates)+1 {
		t.Errorf("GateNames 的条数（%d）≠ 新增（%d）+ 复用（1）", len(eval.GateNames()), len(newGates))
	}
}

// TestGateClosedNeverTouchesPrimitives ③ + ④：关着时**零落痕**，文案点名环境变量、措辞是"未执行"。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	eval.ResetSentinels()
	closed := eval.System(eval.SystemOptions{GateEnv: func(string) string { return "" }})

	// 写盘原语（不经过 System，直接是生产 FS）
	if err := (eval.OSFS{Getenv: func(string) string { return "" }}).CopyTree("/nope", "/nope2", nil); !eval.IsGateClosed(err) {
		t.Errorf("写盘闸门关着时 CopyTree 没有回「闸门关着」：%v", err)
	}
	if err := (eval.OSFS{Getenv: func(string) string { return "" }}).MkdirAll("/nope"); !eval.IsGateClosed(err) {
		t.Errorf("写盘闸门关着时 MkdirAll 没有回「闸门关着」：%v", err)
	}
	// 子进程原语
	if _, err := closed.Run([]string{"docker", "ps"}, "", 5); !eval.IsGateClosed(err) {
		t.Errorf("子进程闸门关着时 Run 没有回「闸门关着」：%v", err)
	}
	if _, err := closed.RunWindows([]string{"taskkill", "/IM", "java.exe", "/F"}, 20); !eval.IsGateClosed(err) {
		t.Errorf("子进程闸门关着时 RunWindows 没有回「闸门关着」：%v", err)
	}
	if _, err := closed.ListenersWithPID(); !eval.IsGateClosed(err) {
		t.Errorf("子进程闸门关着时 ListenersWithPID 没有回「闸门关着」：%v", err)
	}
	// 占端口原语
	if _, err := closed.ListenPort(5090); !eval.IsGateClosed(err) {
		t.Errorf("占端口闸门关着时 ListenPort 没有回「闸门关着」：%v", err)
	}

	if eval.WriteCalls() != 0 || eval.ExternalCalls() != 0 || eval.PortOccupyCalls() != 0 {
		t.Fatalf("闸门关着却有落痕：write=%d external=%d port=%d（哨兵必须在真原语**之前** +1，关着时恒 0）",
			eval.WriteCalls(), eval.ExternalCalls(), eval.PortOccupyCalls())
	}

	message := eval.ErrWriteGateClosed.Error()
	if !strings.Contains(message, eval.EnvAllowWrite) {
		t.Errorf("写盘闸门的文案没有点名环境变量：%s", message)
	}
	if !strings.Contains(message, "未执行") || !strings.Contains(message, "闸门未开") {
		t.Errorf("写盘闸门的文案不是「这一步没做」那个形状：%s", message)
	}
	if strings.Contains(message, "失败") {
		t.Errorf("闸门关着的文案里出现了「失败」（那是「试过了但失败」的假形状）：%s", message)
	}
	if !strings.Contains(eval.ErrPortGateClosed.Error(), eval.EnvAllowPortOccupy) {
		t.Errorf("占端口闸门的文案没有点名环境变量：%s", eval.ErrPortGateClosed.Error())
	}
	if !strings.Contains(eval.ErrSubprocessGateClosed.Error(), eval.EnvAllowSubprocess) {
		t.Errorf("子进程闸门的文案没有点名环境变量：%s", eval.ErrSubprocessGateClosed.Error())
	}
}

// TestGateOpenUsesRealPrimitive ⑤：闸门开着时走的是**真原语**（闸门不是写死的）。
func TestGateOpenUsesRealPrimitive(t *testing.T) {
	open := func(string) string { return "1" }

	eval.ResetSentinels()
	dir := t.TempDir()
	files := eval.OSFS{Getenv: open}
	if err := files.MkdirAll(dir + "/eval-write-probe"); err != nil {
		t.Fatalf("写盘闸门开着时 MkdirAll 失败：%v", err)
	}
	if eval.WriteCalls() != 1 {
		t.Errorf("写盘闸门开着时哨兵没有 +1：%d", eval.WriteCalls())
	}

	// 占端口：用 0（内核分配的临时端口），拿完立刻关 —— 真原语、零持久副作用。
	system := eval.System(eval.SystemOptions{GateEnv: open})
	binding, err := system.ListenPort(0)
	if err != nil {
		t.Fatalf("占端口闸门开着时 ListenPort 失败：%v", err)
	}
	if err := binding.Close(); err != nil {
		t.Fatalf("关掉临时端口失败：%v", err)
	}
	if eval.PortOccupyCalls() != 1 {
		t.Errorf("占端口闸门开着时哨兵没有 +1：%d", eval.PortOccupyCalls())
	}

	// 子进程：`/bin/echo` 在 Linux 沙盒里恒存在；Windows 上这一格由真机验收覆盖。
	if runtime.GOOS == "windows" {
		t.Log("Windows：跳过子进程那一格（/bin/echo 不存在；acceptance/56 在真机上核 ⑤）")
		return
	}
	result, err := system.Run([]string{"/bin/echo", "eval-gate-open"}, "", 30)
	if err != nil {
		t.Fatalf("子进程闸门开着时 Run 失败：%v", err)
	}
	if result.ReturnCode != 0 || !strings.Contains(result.Stdout, "eval-gate-open") {
		t.Errorf("子进程闸门开着时没有真跑出结果：rc=%d stdout=%q", result.ReturnCode, result.Stdout)
	}
	if eval.ExternalCalls() == 0 {
		t.Errorf("子进程闸门开着时哨兵没有 +1")
	}
}

// reflectNilableFields 按**声明序**取 `Deps` 里"静态类型可 nil"的字段名
// （`func` 与 `interface` 两档；`string` / 数值这类不可 nil，本包的 `Deps` 里没有）。
//
// 这里用 `reflect` 是**合法的**：它看的是 `Deps` **类型本身**的字段声明，不是"某个值的动态类型"
// （`go-lessons` 第 222 条讲的是后者 —— `any` 装箱只保留动态类型）。
func reflectNilableFields(t *testing.T, deps eval.Deps) []string {
	t.Helper()
	kind := reflect.TypeOf(deps)
	out := []string{}
	for index := 0; index < kind.NumField(); index++ {
		field := kind.Field(index)
		switch field.Type.Kind() {
		case reflect.Func, reflect.Interface:
			out = append(out, field.Name)
		}
	}
	return out
}

// TestDefaultRunAgentIsLoud 是本层的**装配缺口判据**（不是"看起来没了"）：
// `System()` 没拿到 `RunAgent` 时，交回的必须是**点名它**的"未装配"错误 ——
// **绝不**是一个"跑过了、没问题"的假成功（`go-lessons` 第 75 / 209 条）。
func TestDefaultRunAgentIsLoud(t *testing.T) {
	system := evalSystemForTest()
	if system.RunAgent == nil {
		t.Fatal("默认 RunAgent 是 nil —— 那连「响亮」都做不到，装配守卫会漏判")
	}
	report, err := system.RunAgent(eval.AgentInput{})
	if err == nil {
		t.Fatalf("默认 RunAgent 没有报错，还交回了报告：%+v（这是最危险的假成功）", report)
	}
	if !strings.Contains(err.Error(), "RunAgent") {
		t.Errorf("默认 RunAgent 的错误没有点名缺口：%s", err.Error())
	}
	if !strings.Contains(err.Error(), "未装配") {
		t.Errorf("默认 RunAgent 的错误文案不是「未装配」那个形状：%s", err.Error())
	}
}
