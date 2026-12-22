package envfingerprint_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/reuse"
)

// 生产装配守卫（金标冻不住装配：金标里的注入点**永远是注入的**，于是"生产装配漏一处"
// 在它眼里完全看不见，见 docs §10.4 第 33/43 条）。
func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := envfingerprint.System(envfingerprint.SystemOptions{
		GateEnv: func(string) string { return "" },
		Environ: func(string) string { return "" },
	})
	// 逐项点名：漏一个就会给出「看着像成功」的假指纹（缺 `Which` → 每条命令都"没装"、
	// 缺 `NativeWindows` → Windows 上永远走 POSIX 分支、缺 `Decode` → 中文输出乱码）。
	//
	// 注意"值类型装箱进 `any` 之后 ≠ nil"那条坑（§10.4 第 69 条）：这里是**显式的 nil 比较**，
	// 所以函数值本身为 nil 时会被抓住（不要写 `any(deps.Which) != nil` 那种写法）。
	points := []struct {
		name    string
		present bool
	}{
		{"Which", deps.Which != nil},
		{"Run", deps.Run != nil},
		{"Platform", deps.Platform != nil},
		{"Environ", deps.Environ != nil},
		{"CPUCount", deps.CPUCount != nil},
		{"ReadText", deps.ReadText != nil},
		{"OpenText", deps.OpenText != nil},
		{"Exists", deps.Exists != nil},
		{"ResolveCompose", deps.ResolveCompose != nil},
		{"NativeWindows", deps.NativeWindows != nil},
		{"WindowsListenPorts", deps.WindowsListenPorts != nil},
		{"WindowsMemoryMB", deps.WindowsMemoryMB != nil},
		{"Decode", deps.Decode != nil},
		{"GateEnv", deps.GateEnv != nil},
	}
	if len(points) != 14 {
		t.Fatalf("注入点清单是 14 项，实际 %d 项（改清单时两个守卫单测要一起改）", len(points))
	}
	for _, point := range points {
		if !point.present {
			t.Errorf("生产装配漏了注入点 %s", point.name)
		}
	}
}

// TestRequirePanicsNamingEveryMissingPoint 逐项 drop → `Require()` 必须 panic 并**点名那一项**。
func TestRequirePanicsNamingEveryMissingPoint(t *testing.T) {
	base := envfingerprint.Deps{
		Which:              func(string) string { return "" },
		Run:                func([]string, int) ([]byte, []byte, error) { return nil, nil, nil },
		Platform:           func() envfingerprint.PlatformFacts { return envfingerprint.PlatformFacts{} },
		Environ:            func(string) string { return "" },
		CPUCount:           func() (int, bool) { return 0, false },
		ReadText:           func(string) (string, error) { return "", nil },
		OpenText:           func(string) (string, error) { return "", nil },
		Exists:             func(string) bool { return false },
		ResolveCompose:     func() []string { return nil },
		NativeWindows:      func() bool { return false },
		WindowsListenPorts: func() []int { return nil },
		WindowsMemoryMB:    func() (int, bool, int, bool) { return 0, false, 0, false },
		Decode:             func([]byte) string { return "" },
		GateEnv:            func(string) string { return "" },
	}
	// 底座自身必须能过（否则下面"drop 一项"的实验说明不了任何事）。
	base.Require()

	drops := []struct {
		name string
		drop func(*envfingerprint.Deps)
	}{
		{"Which", func(d *envfingerprint.Deps) { d.Which = nil }},
		{"Run", func(d *envfingerprint.Deps) { d.Run = nil }},
		{"Platform", func(d *envfingerprint.Deps) { d.Platform = nil }},
		{"Environ", func(d *envfingerprint.Deps) { d.Environ = nil }},
		{"CPUCount", func(d *envfingerprint.Deps) { d.CPUCount = nil }},
		{"ReadText", func(d *envfingerprint.Deps) { d.ReadText = nil }},
		{"OpenText", func(d *envfingerprint.Deps) { d.OpenText = nil }},
		{"Exists", func(d *envfingerprint.Deps) { d.Exists = nil }},
		{"ResolveCompose", func(d *envfingerprint.Deps) { d.ResolveCompose = nil }},
		{"NativeWindows", func(d *envfingerprint.Deps) { d.NativeWindows = nil }},
		{"WindowsListenPorts", func(d *envfingerprint.Deps) { d.WindowsListenPorts = nil }},
		{"WindowsMemoryMB", func(d *envfingerprint.Deps) { d.WindowsMemoryMB = nil }},
		{"Decode", func(d *envfingerprint.Deps) { d.Decode = nil }},
		{"GateEnv", func(d *envfingerprint.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != 14 {
		t.Fatalf("drop 清单是 14 项，实际 %d 项", len(drops))
	}
	for _, item := range drops {
		deps := base
		item.drop(&deps)
		func() {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("缺 %s 时 Require() 没有 panic（会给出假指纹）", item.name)
					return
				}
				text, _ := recovered.(string)
				if !strings.Contains(text, item.name) {
					t.Errorf("缺 %s 时 panic 的信息没有点名它：%v", item.name, recovered)
				}
			}()
			deps.Require()
		}()
	}
}

// TestGateClosedNeverStartsProcess 闸门关着时：一次子进程都不起，且**不返回**"试过了都失败"的形状。
//
// 落痕哨兵是唯一观测点（§10.4 第 55/105 条）：真起进程只是"跑一次"就能看出来的事，
// 不替换原语就没法在单测里把"没跑"与"跑了但失败"分开。
func TestGateClosedNeverStartsProcess(t *testing.T) {
	envfingerprint.ResetExternalCalls()
	deps := envfingerprint.System(envfingerprint.SystemOptions{
		GateEnv: func(string) string { return "" }, // 全空 = 闸门关着
		Environ: os.Getenv,
	})

	// ① `Capture` 折成 nil（= 参考实现"这条命令没成"的既有形状），不是 error。
	if value := deps.Capture([]string{"docker", "--version"}, 5); value != nil {
		t.Errorf("闸门关着时 Capture 该给 nil，实际 %q", *value)
	}
	// ② 整条指纹能算出来（不 panic、不报错），命令相关的字段如实为空。
	fingerprint := envfingerprint.CollectEnv(deps)
	if fingerprint.DockerVersion != nil || fingerprint.ComposeVersion != nil ||
		fingerprint.KubectlVersion != nil || fingerprint.HelmVersion != nil {
		t.Errorf("闸门关着时版本字段该为空：%v", fingerprint.ToDict())
	}
	if len(fingerprint.PortsInUse) != 0 {
		t.Errorf("闸门关着时监听端口该为空，实际 %v", fingerprint.PortsInUse)
	}
	// ③ 平台事实那一半**不挂闸门**（读 /proc、读环境、查 PATH 不是危险原语）——
	//    所以 system 一定非空（否则就是把"非危险原语"也一起挡掉了）。
	if fingerprint.System == nil || *fingerprint.System == "" {
		t.Errorf("平台事实不该被闸门挡住：%v", fingerprint.System)
	}
	// ④ 落痕哨兵恒 0。
	if calls := envfingerprint.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着时生产原语被调用 %d 次（该恒为 0）", calls)
	}
	if !envfingerprint.GateClosed(func(string) string { return "" }) {
		t.Error("GateClosed 该如实回答「关着」")
	}
	if envfingerprint.GateClosed(func(string) string { return "1" }) {
		t.Error("GateClosed 在闸门开着时该回 false")
	}
}

// TestGateOpenUsesInjectedPrimitives 闸门开着时走**真原语**（把原语换成"看得见"的假件）。
//
// 这一条与上一条配对：证明闸门不是"写死关着"的（§10.4 第 71 条的同族）。
func TestGateOpenUsesInjectedPrimitives(t *testing.T) {
	// 生产 `Run` 在闸门开着时会真的去起进程 —— 所以这里**不调它**：改用注入的假件走完整条链，
	// 断言"闸门开着这一档确实会经过 Run"。
	seen := int32(0)
	deps := envfingerprint.Deps{
		Which: func(name string) string { return "/usr/bin/" + name },
		Run:   func(argv []string, timeout int) ([]byte, []byte, error) { seen++; return []byte("v1\n"), nil, nil },
		Platform: func() envfingerprint.PlatformFacts {
			return envfingerprint.PlatformFacts{System: "Linux"}
		},
		Environ:            func(string) string { return "" },
		CPUCount:           func() (int, bool) { return 1, true },
		ReadText:           func(string) (string, error) { return "", errors.New("没有") },
		OpenText:           func(string) (string, error) { return "", errors.New("没有") },
		Exists:             func(string) bool { return false },
		ResolveCompose:     func() []string { return []string{"docker", "compose"} },
		NativeWindows:      func() bool { return false },
		WindowsListenPorts: func() []int { return nil },
		WindowsMemoryMB:    func() (int, bool, int, bool) { return 0, false, 0, false },
		Decode:             func(raw []byte) string { return string(raw) },
		GateEnv:            func(string) string { return "1" },
	}
	deps.Require()
	_ = envfingerprint.CollectEnv(deps)
	if seen == 0 {
		t.Error("闸门开着时该真去跑命令（这里走的是注入的假件，一次都没经过 Run）")
	}
}

// TestGateConstantIsShared 同一道闸门挂多层 → 常量名必须**逐字节相等**（§10.4 第 119 条）。
//
// 子进程闸门现在挂五处（`internal/intake` / `internal/compose` / `internal/reuse` /
// `internal/envfingerprint` 的原语 + `internal/envfingerprint` 给 `winhost` 的那一层）。
// 改一处忘一处就会出现"开了一个闸门、另一个还在挡"的怪现象。
func TestGateConstantIsShared(t *testing.T) {
	if envfingerprint.EnvAllowSubprocess != intake.EnvAllowSubprocess {
		t.Errorf("envfingerprint 的子进程闸门名（%s）与 intake（%s）不一致",
			envfingerprint.EnvAllowSubprocess, intake.EnvAllowSubprocess)
	}
	if envfingerprint.EnvAllowSubprocess != compose.EnvAllowSubprocess {
		t.Errorf("envfingerprint 的子进程闸门名（%s）与 compose（%s）不一致",
			envfingerprint.EnvAllowSubprocess, compose.EnvAllowSubprocess)
	}
	if envfingerprint.EnvAllowSubprocess != reuse.EnvAllowSubprocess {
		t.Errorf("envfingerprint 的子进程闸门名（%s）与 reuse（%s）不一致",
			envfingerprint.EnvAllowSubprocess, reuse.EnvAllowSubprocess)
	}
}
