package setupwizard_test

// 装配守卫（P5）：这一层最危险的错误不是"某一句话术算错"，而是**注入点悄悄缺一个** ——
// 缺 `Run` 就永远装不上东西（用户看到"装失败了"，其实是装配缺了一块）、缺 `SetLLMAPIKey`
// 用户粘的 key 一个字都不落盘、缺 `DesktopPath` 永远找不到 Docker Desktop。
//
// 四条判据：① 生产装配逐项非 nil（且与 `InjectionPointCount` 对账）；
// ② 逐项 drop → `Require()` 必须 **panic 且点名那一个**；③ 闸门关着时**零落痕**；
// ④ 判据文件里没有 `DEPLOYFIX_` 字面量（闸门只许声明在 `gates.go`、只许挂在 `system.go` 的原语上）。
//
// ⚠ **值类型装箱进 `any` 之后不等于 nil**（§10.4 第 69 条）：所以 drop 那一条必须在
// `Deps` 上**直接置 nil**，不能走 `any` 中转 —— 中转过的 nil 判不出来，守卫会退化成摆设。

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/setupwizard"
)

func systemForTest(t *testing.T) setupwizard.Deps {
	t.Helper()
	return setupwizard.System(setupwizard.SystemOptions{
		Version:    "9.9.9-test",
		Home:       t.TempDir(),
		ConfigFile: filepath.Join(t.TempDir(), "config.toml"),
		GateEnv:    func(string) string { return "" },
	})
}

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := systemForTest(t)
	checks := []struct {
		name  string
		value any
	}{
		{"IsTTY", system.IsTTY},
		{"LoadConfig", system.LoadConfig},
		{"ConfigPath", system.ConfigPath},
		{"BuildCaps", system.BuildCaps},
		{"LookPath", system.LookPath},
		{"IsFile", system.IsFile},
		{"DesktopPath", system.DesktopPath},
		{"SetLLMAPIKey", system.SetLLMAPIKey},
		{"RunSelfcheck", system.RunSelfcheck},
		{"Run", system.Run},
		{"Prompt", system.Prompt},
		{"GateEnv", system.GateEnv},
	}
	if len(checks) != setupwizard.InjectionPointCount {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), setupwizard.InjectionPointCount)
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestInjectionPointCountMatchesStruct 是**清单自己的锚**：`Deps` 的函数字段数必须等于
// `InjectionPointCount`（`reflect` 按结构现算 —— "加了钩子忘了改那个数"当场红）。
func TestInjectionPointCountMatchesStruct(t *testing.T) {
	typ := reflect.TypeOf(setupwizard.Deps{})
	funcFields := []string{}
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		if field.Type.Kind() == reflect.Func {
			funcFields = append(funcFields, field.Name)
		}
	}
	if len(funcFields) != setupwizard.InjectionPointCount {
		t.Fatalf("`Deps` 有 %d 个函数字段（%v）、包自报 %d 个",
			len(funcFields), funcFields, setupwizard.InjectionPointCount)
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := systemForTest(t)
	drops := []struct {
		name string
		drop func(d *setupwizard.Deps)
	}{
		{"IsTTY", func(d *setupwizard.Deps) { d.IsTTY = nil }},
		{"LoadConfig", func(d *setupwizard.Deps) { d.LoadConfig = nil }},
		{"ConfigPath", func(d *setupwizard.Deps) { d.ConfigPath = nil }},
		{"BuildCaps", func(d *setupwizard.Deps) { d.BuildCaps = nil }},
		{"LookPath", func(d *setupwizard.Deps) { d.LookPath = nil }},
		{"IsFile", func(d *setupwizard.Deps) { d.IsFile = nil }},
		{"DesktopPath", func(d *setupwizard.Deps) { d.DesktopPath = nil }},
		{"SetLLMAPIKey", func(d *setupwizard.Deps) { d.SetLLMAPIKey = nil }},
		{"RunSelfcheck", func(d *setupwizard.Deps) { d.RunSelfcheck = nil }},
		{"Run", func(d *setupwizard.Deps) { d.Run = nil }},
		{"Prompt", func(d *setupwizard.Deps) { d.Prompt = nil }},
		{"GateEnv", func(d *setupwizard.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != setupwizard.InjectionPointCount {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), setupwizard.InjectionPointCount)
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

// TestSystemPanicsOnMissingMachineFacts 机器事实（版本 / 配置文件路径）缺一个都必须当场 panic。
func TestSystemPanicsOnMissingMachineFacts(t *testing.T) {
	cases := []struct {
		name  string
		opts  setupwizard.SystemOptions
		field string
	}{
		{"Version", setupwizard.SystemOptions{ConfigFile: "/tmp/x/config.toml"}, "Version"},
		{"ConfigFile", setupwizard.SystemOptions{Version: "9.9.9"}, "ConfigFile"},
	}
	for _, item := range cases {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("System 缺 %s 时没有 panic（静默兜底 = 假装配）", item.field)
				}
			}()
			setupwizard.System(item.opts)
		}()
	}
}

// ── 闸门守卫（本层**新增一道**写盘闸门 + **复用**子进程闸门）────────────────────

// existingWriteGates 是**既有**的每一道写盘闸门（第 176 / 193 条：先数原语、再定闸门数）。
var existingWriteGates = []string{
	"DEPLOYFIX_AGENT_ALLOW_WRITE",
	"DEPLOYFIX_DEPS_ALLOW_WRITE",
	"DEPLOYFIX_ENGINE_ALLOW_WRITE",
	"DEPLOYFIX_INSTALL_ALLOW_WRITE",
	"DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE",
	"DEPLOYFIX_PACKAGING_ALLOW_WRITE",
	"DEPLOYFIX_RELEASE_ALLOW_WRITE",
	"DEPLOYFIX_SELFCHECK_ALLOW_WRITE",
	"DEPLOYFIX_WINSERVICE_ALLOW_WRITE",
}

// TestGateNamesAreFamilyAndDistinct ① 名字属于家族；② 与**既有每一道**都不同名。
//
// 撞名 = 两道闸门联动，用户开一道连带开了另一道。子进程那道**刻意**逐字节同名
// （共用的原语只有一套，重写一个名字就是判据分叉）—— 所以它单列一条断言。
func TestGateNamesAreFamilyAndDistinct(t *testing.T) {
	if setupwizard.EnvAllowWrite != "DEPLOYFIX_SETUPWIZARD_ALLOW_WRITE" {
		t.Errorf("写盘闸门改名了：%s", setupwizard.EnvAllowWrite)
	}
	for _, gate := range existingWriteGates {
		if setupwizard.EnvAllowWrite == gate {
			t.Errorf("新闸门与既有的 %s 撞名（两道闸门会联动）", gate)
		}
	}
	if setupwizard.EnvAllowSubprocess != "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS" {
		t.Errorf("子进程闸门必须与 intake/deps/verify/… **逐字节同名**：%s",
			setupwizard.EnvAllowSubprocess)
	}
	names := setupwizard.GateNames()
	if len(names) != 2 {
		t.Fatalf("GateNames() 应回 2 道，实际 %d", len(names))
	}
	newNames := setupwizard.NewGateNames()
	if len(newNames) != 1 || newNames[0] != setupwizard.EnvAllowWrite {
		t.Fatalf("NewGateNames() 必须只有新加的那一道：%v", newNames)
	}
}

// TestGateClosedNeverTouchesPrimitives ③ 关着时**零落痕**、文案是"未执行"且点名环境变量。
//
// 哨兵在真写盘 / 真起进程**之前** +1；关着闸门时它们恒 0 —— 这是"闸门挂在生产原语上、
// 而不是挂在业务层"的机械证据（§10.4 第 108 条）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	dir := t.TempDir()
	configFile := filepath.Join(dir, "config.toml")
	before := []byte("[llm]\napi_key = \"\"\n")
	if err := os.WriteFile(configFile, before, 0o644); err != nil {
		t.Fatalf("造临时配置失败：%v", err)
	}
	deps := setupwizard.System(setupwizard.SystemOptions{
		Version: "9.9.9-test", Home: dir, ConfigFile: configFile,
		GateEnv: func(string) string { return "" },
	})
	setupwizard.ResetSentinels()

	// ① 子进程原语：如实回闸门错，且**一个进程都不起**。
	if _, err := deps.Run([]string{"echo", "x"}, 5); !errors.Is(err, setupwizard.ErrSubprocessGateClosed) {
		t.Errorf("子进程闸门关着时必须回 ErrSubprocessGateClosed，实际 %v", err)
	}
	message := setupwizard.ErrSubprocessGateClosed.Error()
	if !strings.Contains(message, setupwizard.EnvAllowSubprocess) ||
		!strings.Contains(message, "未执行") {
		t.Errorf("子进程闸门文案必须点名环境变量 + 说「未执行」：%s", message)
	}

	// ② 写盘原语：如实回闸门错，且**一个字节都不落盘**（连 `.bak` 都不许出现）。
	if _, err := deps.SetLLMAPIKey("sk-should-not-land"); !errors.Is(err, setupwizard.ErrWriteGateClosed) {
		t.Errorf("写盘闸门关着时必须回 ErrWriteGateClosed，实际 %v", err)
	}
	message = setupwizard.ErrWriteGateClosed.Error()
	if !strings.Contains(message, setupwizard.EnvAllowWrite) || !strings.Contains(message, "未执行") {
		t.Errorf("写盘闸门文案必须点名环境变量 + 说「未执行」：%s", message)
	}
	if after, err := os.ReadFile(configFile); err != nil || string(after) != string(before) {
		t.Errorf("写盘闸门关着时配置文件被改动了：%q（读盘 err=%v）", string(after), err)
	}
	if _, err := os.Stat(configFile + ".bak"); err == nil {
		t.Errorf("写盘闸门关着时连备份都不该出现：%s.bak", configFile)
	}

	// ③ 容器环境探测原语：复用 capabilities 那道闸门，同样零落痕。
	if _, err := deps.DesktopPath(); err == nil {
		t.Error("容器探测闸门关着时 DesktopPath 必须如实回 error")
	} else if !strings.Contains(err.Error(), "DEPLOYFIX_CAPS_ALLOW_CONTAINER") {
		t.Errorf("容器探测闸门文案必须点名它复用的那道环境变量：%v", err)
	}

	if setupwizard.ExternalCalls() != 0 {
		t.Errorf("闸门关着，但生产子进程（含容器探测）原语落了 %d 次痕", setupwizard.ExternalCalls())
	}
	if setupwizard.WriteCalls() != 0 {
		t.Errorf("闸门关着，但生产写盘原语落了 %d 次痕", setupwizard.WriteCalls())
	}
}

// TestGateOpenUsesPrimitives ④ 开着时**真的**走到生产原语（否则"闸门关着零落痕"可能只是
// 因为那条路根本不通 —— 一条恒真的判据）。
func TestGateOpenUsesPrimitives(t *testing.T) {
	dir := t.TempDir()
	configFile := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(configFile, []byte("[llm]\n[[llm.providers]]\nname = \"deepseek\"\n"),
		0o644); err != nil {
		t.Fatalf("造临时配置失败：%v", err)
	}
	open := func(string) string { return "1" }
	deps := setupwizard.System(setupwizard.SystemOptions{
		Version: "9.9.9-test", Home: dir, ConfigFile: configFile, GateEnv: open,
	})
	setupwizard.ResetSentinels()

	// 子进程：用一个**必然起不来**的 argv（`proc.RunText` 会回 error），
	// 但哨兵必须 +1 —— 那证明"真的走到了生产原语"，而不是被某处静默兜住了。
	if _, err := deps.Run([]string{"deployfix-绝对不存在的二进制-9f3c"}, 5); err == nil {
		t.Error("起不来的 argv 应当回 error")
	}
	if setupwizard.ExternalCalls() != 1 {
		t.Errorf("闸门开着时子进程原语应当落 1 次痕，实际 %d", setupwizard.ExternalCalls())
	}

	// 写盘：真的写进临时配置（`internal/config.SetLLMAPIKey` 那一份唯一实现）+
	// 备份 `.bak`；闸门开着时哨兵 +1。
	path, err := deps.SetLLMAPIKey("sk-real-write")
	if err != nil {
		t.Fatalf("闸门开着时写 key 不该失败：%v", err)
	}
	if path != configFile {
		t.Errorf("写盘落点必须是 **CLI 同一个** ConfigFile：%q ≠ %q", path, configFile)
	}
	if setupwizard.WriteCalls() != 1 {
		t.Errorf("闸门开着时写盘原语应当落 1 次痕，实际 %d", setupwizard.WriteCalls())
	}
	after, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatalf("读回配置失败：%v", err)
	}
	if !strings.Contains(string(after), "sk-real-write") {
		t.Errorf("闸门开着时 key 必须真的落盘：%q", string(after))
	}
	if _, err := os.Stat(configFile + ".bak"); err != nil {
		t.Errorf("写 key 前必须留下 .bak（参考实现的备份纪律）：%v", err)
	}
}

// TestNoBareGateLiteralInJudgementFiles：**闸门只许声明在 `gates.go`、只许挂在 `system.go`
// 的生产原语上** —— 判据文件（`setupwizard.go`）里出现 `DEPLOYFIX_` 字面量就是"闸门挂在了业务层"。
//
// `system.go` 里只许**引用常量**（`GateClosedSubprocess(getenv)` / `capabilities.EnvAllowContainer`），
// 不许出现裸字面量 —— 所以这两个文件一起扫。
//
// 判据走 `go/parser` 的**字符串字面量**扫描（与 `acceptance/40` ⑫.7 同一口径）：
// 注释里提到 `DEPLOYFIX_` 不算（那是说明），代码里出现才算。
func TestNoBareGateLiteralInJudgementFiles(t *testing.T) {
	dir := filepath.Dir(sourceFile(t))
	for _, name := range []string{"setupwizard.go", "system.go"} {
		source, err := os.ReadFile(filepath.Join(dir, name))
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
			t.Errorf("%s 里出现了 `DEPLOYFIX_` 字面量（%v）—— 闸门只许声明在 gates.go、"+
				"只许挂在 system.go 的生产原语上（判据层不许认识闸门）", name, offenders)
		}
	}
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
