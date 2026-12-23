package winservice_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/winservice"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺一个原语 = 那一步悄悄不做，而调用方以为做了），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"。

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := winservice.System(winservice.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"Platform", system.Platform},
		{"Which", system.Which},
		{"Environ", system.Environ},
		{"Getcwd", system.Getcwd},
		{"HomeDir", system.HomeDir},
		{"FS", system.FS},
		{"Run", system.Run},
		{"ServiceState", system.ServiceState},
		{"TokenElevation", system.TokenElevation},
		{"GateEnv", system.GateEnv},
	}
	if len(checks) != winservice.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), winservice.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil** —— 所以这里必须在 `Deps` 上直接置 nil 再判，
// 不能走 `any` 中转（中转过的 nil 判不出来，这条守卫会退化成永远绿的摆设）。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := winservice.System(winservice.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *winservice.Deps)
	}{
		{"Platform", func(d *winservice.Deps) { d.Platform = nil }},
		{"Which", func(d *winservice.Deps) { d.Which = nil }},
		{"Environ", func(d *winservice.Deps) { d.Environ = nil }},
		{"Getcwd", func(d *winservice.Deps) { d.Getcwd = nil }},
		{"HomeDir", func(d *winservice.Deps) { d.HomeDir = nil }},
		{"FS", func(d *winservice.Deps) { d.FS = nil }},
		{"Run", func(d *winservice.Deps) { d.Run = nil }},
		{"ServiceState", func(d *winservice.Deps) { d.ServiceState = nil }},
		{"TokenElevation", func(d *winservice.Deps) { d.TokenElevation = nil }},
		{"GateEnv", func(d *winservice.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != winservice.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), winservice.InjectionPointCount())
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

// ── 闸门守卫（这一层**新增一道**写盘闸门 + **复用**子进程闸门）────────────────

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
}

// TestGateNamesAreFamilyAndDistinct ① 名字属于家族；② 与**既有每一道**都不同名。
//
// 撞名 = 两道闸门联动，用户开一道连带开了另一道。子进程那道**刻意**逐字节同名
// （共用的原语只有一套，重写一个名字就是判据分叉）—— 所以它单列一条断言。
func TestGateNamesAreFamilyAndDistinct(t *testing.T) {
	if winservice.EnvAllowWrite != "DEPLOYFIX_WINSERVICE_ALLOW_WRITE" {
		t.Errorf("写盘闸门改名了：%s", winservice.EnvAllowWrite)
	}
	for _, gate := range existingWriteGates {
		if winservice.EnvAllowWrite == gate {
			t.Errorf("新闸门与既有的 %s 撞名（两道闸门会联动）", gate)
		}
	}
	if winservice.EnvAllowSubprocess != "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS" {
		t.Errorf("子进程闸门必须与 intake/deps/verify/... **逐字节同名**：%s",
			winservice.EnvAllowSubprocess)
	}
	names := winservice.GateNames()
	if len(names) != 2 {
		t.Fatalf("GateNames() 应回 2 道，实际 %d", len(names))
	}
	newNames := winservice.NewGateNames()
	if len(newNames) != 1 || newNames[0] != winservice.EnvAllowWrite {
		t.Fatalf("NewGateNames() 必须只有新加的那一道：%v", newNames)
	}
}

// TestGateClosedNeverTouchesPrimitives ③④ 关着时**零落痕**、文案是"未执行"且点名环境变量。
//
// 哨兵在真写盘 / 真起进程**之前** +1；关着闸门时它们恒 0 —— 这是"闸门挂在生产原语上、
// 而不是挂在业务层"的机械证据（§10.4 第 108 条）。
func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	deps := winservice.System(winservice.SystemOptions{GateEnv: func(string) string { return "" }})
	target := filepath.Join(t.TempDir(), "deployfix-web.cmd")

	files := newFilesObject(map[string]string{target: "@echo off\r\n"})
	plan := winservice.ServicePlan{Name: "web", Command: "cmd /c run.cmd",
		Mechanism: winservice.MechanismStartup, Reason: "（单测）", Files: files}
	winservice.ResetSentinels()
	result := winservice.ApplyPlan(deps, plan, nil, nil, false)
	if winservice.WriteCalls() != 0 {
		t.Errorf("写盘闸门关着，但生产写盘原语落了 %d 次痕", winservice.WriteCalls())
	}
	if len(result.Failed) != 1 {
		t.Fatalf("闸门关着时应当如实报一次失败，实际 %+v", result.Failed)
	}
	message := result.Failed[0].Output
	if !strings.Contains(message, winservice.EnvAllowWrite) {
		t.Errorf("失败文案必须点名环境变量：%s", message)
	}
	if !strings.Contains(message, "未执行") {
		t.Errorf("失败文案必须是「未执行」而不是「试过了但失败」：%s", message)
	}
	if strings.Contains(message, "Permission denied") {
		t.Errorf("闸门关着时不许出现操作系统的失败措辞：%s", message)
	}
	if _, err := os.Stat(target); err == nil {
		t.Errorf("闸门关着时一个字节都不该落盘：%s", target)
	}

	// 写面的**另外两个原语**单独判（**第七批合并轮补的一条判据**，理由见下）：
	//
	// 上面那条 `Files` 路径会先在 `MkdirAll` 上失败 ⇒ `WriteText` 的"闸门关着"那一支
	// **一次都走不到**；`Unlink` 只有 `Removals` 那条路才走得到。反证实测（第七批合并轮
	// 的 `probe_batch7_negative.sh` ③）：**只把 `WriteText` 的哨兵次序改坏时没有红** ——
	// 不是判据放宽，而是**那条分支根本没被走到**（`go-lessons.md` 第 208 条同族、
	// 第 218 条记的就是这一处）。⇒ 三个写面原语**逐个直接调用**，各自判"如实回闸门错"
	// 且**零落痕**（哨兵必须在闸门判定**之后**）。
	winservice.ResetSentinels()
	for name, err := range map[string]error{
		"MkdirAll":  deps.FS.MkdirAll(filepath.Join(t.TempDir(), "d")),
		"WriteText": deps.FS.WriteText(filepath.Join(t.TempDir(), "w.cmd"), "x", "\n"),
		"Unlink":    deps.FS.Unlink(filepath.Join(t.TempDir(), "u")),
	} {
		if !errors.Is(err, winservice.ErrWriteGateClosed) {
			t.Errorf("%s：闸门关着时必须如实回 ErrWriteGateClosed，实际 %v", name, err)
		}
	}
	if winservice.WriteCalls() != 0 {
		t.Errorf("闸门关着，但生产写盘原语落了 %d 次痕（三个写面原语都要零落痕）",
			winservice.WriteCalls())
	}

	steps := winservice.ServicePlan{Name: "web", Mechanism: winservice.MechanismSystemdUser,
		Reason: "（单测）", Steps: [][]string{{"systemctl", "--user", "daemon-reload"}}}
	winservice.ResetSentinels()
	result = winservice.ApplyPlan(deps, steps, nil, nil, false)
	if winservice.ExternalCalls() != 0 {
		t.Errorf("子进程闸门关着，但生产子进程原语落了 %d 次痕", winservice.ExternalCalls())
	}
	if len(result.Failed) != 1 ||
		!strings.Contains(result.Failed[0].Output, winservice.EnvAllowSubprocess) ||
		!strings.Contains(result.Failed[0].Output, "未执行") {
		t.Errorf("子进程闸门关着时的文案不对：%+v", result.Failed)
	}
}

// TestGateOpenUsesRealPrimitives ⑤ 闸门**开着**时走的是真原语（证明闸门不是写死的）。
//
// **只碰临时目录 + 一条无害命令**（安全铁律：绝不真装服务 / 真写启动文件夹 / 真改注册表）。
func TestGateOpenUsesRealPrimitives(t *testing.T) {
	open := func(string) string { return "1" }
	deps := winservice.System(winservice.SystemOptions{GateEnv: open})
	target := filepath.Join(t.TempDir(), "sub", "deployfix-web.cmd")
	content := "@echo off\r\nrem x\r\n"

	plan := winservice.ServicePlan{Name: "web", Mechanism: winservice.MechanismStartup,
		Reason: "（单测）", Files: newFilesObject(map[string]string{target: content})}
	winservice.ResetSentinels()
	result := winservice.ApplyPlan(deps, plan, nil, nil, false)
	if len(result.Failed) != 0 {
		t.Fatalf("闸门开着时写盘不该失败：%+v", result.Failed)
	}
	if winservice.WriteCalls() != 2 {
		t.Errorf("闸门开着时应当真写盘两次（mkdir + write_text），实际 %d", winservice.WriteCalls())
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("写出来的文件读不回来：%v", err)
	}
	if string(raw) != content {
		t.Errorf("写出来的字节不对：%q", string(raw))
	}

	harmless := []string{"true"}
	if runtime.GOOS == "windows" {
		harmless = []string{"cmd", "/c", "exit 0"}
	}
	winservice.ResetSentinels()
	code, output := deps.Run(harmless, 30)
	if winservice.ExternalCalls() != 1 {
		t.Errorf("闸门开着时真起进程应当落 1 次痕，实际 %d", winservice.ExternalCalls())
	}
	if code != 0 {
		t.Errorf("无害命令应当回 0，实际 %d（%s）", code, output)
	}
}

// TestElevatedStepsNeverReachTheRunner 是 D4 的**行为面**守卫
// （结构面在 `guard_test.go` 的 `TestElevatedStepsAreNeverExecuted`）。
//
// 提权步骤只许出现在 `Blocked` 里：`Ran` 必须为空、runner 一次都不许被叫到。
func TestElevatedStepsNeverReachTheRunner(t *testing.T) {
	deps := winservice.System(winservice.SystemOptions{GateEnv: func(string) string { return "" }})
	elevated := [][]string{
		{"sc", "create", "web", "binPath=", "cmd /c run.cmd", "start=", "auto"},
		{"sc", "start", "web"},
	}
	plan := winservice.ServicePlan{Name: "web", Command: "cmd /c run.cmd",
		Mechanism: winservice.MechanismSCM, Reason: "（单测）",
		Manual: "sc create web binPath= \"cmd /c run.cmd\" start= auto", ElevatedSteps: elevated}

	runnerCalls := [][]string{}
	runner := func(argv []string) (int, string) {
		runnerCalls = append(runnerCalls, argv)
		return 0, ""
	}
	result := winservice.ApplyPlan(deps, plan, runner, nil, false)
	if len(runnerCalls) != 0 {
		t.Fatalf("提权步骤被交给 runner 了（D4 违规）：%v", runnerCalls)
	}
	if len(result.Ran) != 0 {
		t.Fatalf("提权步骤出现在 Ran 里（D4 违规）：%v", result.Ran)
	}
	if len(result.Blocked) != len(elevated) {
		t.Fatalf("提权步骤必须逐条列进 Blocked：%v", result.Blocked)
	}
	if !strings.Contains(strings.Join(result.Notes, "\n"), plan.Manual) {
		t.Fatalf("可复制的那一行必须出现在提示里：%v", result.Notes)
	}
	if !errors.Is(winservice.ErrWriteGateClosed, winservice.GateClosedError{
		Env: winservice.EnvAllowWrite}) {
		t.Fatal("GateClosedError 的 errors.Is 判等坏了")
	}
}

func newFilesObject(files map[string]string) *pyjson.Object {
	out := pyjson.NewObject()
	keys := make([]string, 0, len(files))
	for key := range files {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		out.Set(key, files[key])
	}
	return out
}
