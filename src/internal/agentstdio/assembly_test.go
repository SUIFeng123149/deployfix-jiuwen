package agentstdio_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/agentstdio"
	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/toolchain"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺一个原语 = 那一步悄悄不做，而调用方以为做了），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"。
//
// 清单必须与 `agentstdio.InjectionPointCount()`（17）逐项对账 —— 对不上就说明漏了一个。

// TestSystemHasEveryInjectionPoint 生产装配逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := agentstdio.System(agentstdio.SystemOptions{
		Version: "9.9.9",
		Stdin:   strings.NewReader(""),
		Stdout:  io.Discard,
		Stderr:  io.Discard,
		GateEnv: func(string) string { return "" },
	})
	checks := []struct {
		name  string
		value any
	}{
		{"Stdin", system.Stdin},
		{"Stdout", system.Stdout},
		{"Stderr", system.Stderr},
		{"PID", system.PID},
		{"RuntimeVersion", system.RuntimeVersion},
		{"Clock", system.Clock},
		{"UUID", system.UUID},
		{"Spawn", system.Spawn},
		{"WorkerFactory", system.WorkerFactory},
		{"Store", system.Store},
		{"Capabilities", system.Capabilities},
		{"NormalizeLocation", system.NormalizeLocation},
		{"Classify", system.Classify},
		{"Selfcheck", system.Selfcheck},
		{"GateEnv", system.GateEnv},
		{"Config", system.Config},
		{"LoadConfig", system.LoadConfig},
	}
	if len(checks) != agentstdio.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), agentstdio.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
	// `Version` 是**值输入**（不是"缝"），所以装箱进 `any` 判不出空串 —— 单独钉一条。
	if system.Version != "9.9.9" {
		t.Errorf("Version 没有被原样接上：%q", system.Version)
	}
	// `Clock` 的两件事都在（结构体非 nil 不等于两个方法非 nil）。
	if system.Clock.Now == nil || system.Clock.Sleep == nil {
		t.Error("Clock 的 Now / Sleep 必须都接上")
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
//
// **值类型装箱进 `any` 之后不等于 nil** —— 所以这里必须在 `Deps` 上直接置 nil 再判，
// 不能走 `any` 中转（中转过的 nil 判不出来，这条守卫会退化成永远绿的摆设）。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := agentstdio.System(agentstdio.SystemOptions{
		Version: "9.9.9",
		Stdin:   strings.NewReader(""),
		Stdout:  io.Discard,
		Stderr:  io.Discard,
		GateEnv: func(string) string { return "" },
	})
	drops := []struct {
		name string
		drop func(d *agentstdio.Deps)
	}{
		{"Stdin", func(d *agentstdio.Deps) { d.Stdin = nil }},
		{"Stdout", func(d *agentstdio.Deps) { d.Stdout = nil }},
		{"Stderr", func(d *agentstdio.Deps) { d.Stderr = nil }},
		{"PID", func(d *agentstdio.Deps) { d.PID = nil }},
		{"RuntimeVersion", func(d *agentstdio.Deps) { d.RuntimeVersion = nil }},
		{"Clock", func(d *agentstdio.Deps) { d.Clock = nil }},
		{"UUID", func(d *agentstdio.Deps) { d.UUID = nil }},
		{"Spawn", func(d *agentstdio.Deps) { d.Spawn = nil }},
		{"WorkerFactory", func(d *agentstdio.Deps) { d.WorkerFactory = nil }},
		{"Store", func(d *agentstdio.Deps) { d.Store = nil }},
		{"Capabilities", func(d *agentstdio.Deps) { d.Capabilities = nil }},
		{"NormalizeLocation", func(d *agentstdio.Deps) { d.NormalizeLocation = nil }},
		{"Classify", func(d *agentstdio.Deps) { d.Classify = nil }},
		{"Selfcheck", func(d *agentstdio.Deps) { d.Selfcheck = nil }},
		{"GateEnv", func(d *agentstdio.Deps) { d.GateEnv = nil }},
		{"Config", func(d *agentstdio.Deps) { d.Config = nil }},
		{"LoadConfig", func(d *agentstdio.Deps) { d.LoadConfig = nil }},
	}
	if len(drops) != agentstdio.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), agentstdio.InjectionPointCount())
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

// TestSystemRejectsEmptyVersion 空版本**当场 panic**（钉死一个常量会让每次 bump 都漏一处）。
func TestSystemRejectsEmptyVersion(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Version 为空时 System 必须 panic")
		}
	}()
	agentstdio.System(agentstdio.SystemOptions{GateEnv: func(string) string { return "" }})
}

// TestSystemSmoke 走**生产的那一份**自检（单测与真机验收共用它，避免"测试自己列一张表"）。
func TestSystemSmoke(t *testing.T) {
	if err := agentstdio.SystemSmoke(); err != nil {
		t.Fatalf("生产装配自检失败：%v", err)
	}
}

// ── 闸门：本层**不新增**（§10.4 第 176 / 193 条）──────────────────────────────

// TestLayerDeclaresNoGateOfItsOwn 本层没有危险原语 ⇒ 一道闸门都不许造。
//
// 判据（源码级，可复算）：包内任何一行 `DEPLOYFIX_` **只许出现在注释里**。
// 为什么必须是这条而不是"某个常量等于空"：造闸门的手法是**加一个字符串常量**
// （`DEPLOYFIX_AGENTSTDIO_ALLOW_XXX`）—— 只要它出现在非注释行上，这条守卫立刻红。
// 参考实现里这一层的动作是"读 stdin / 写 stdout / 写 stderr"，**没有一样是碰机器**。
func TestLayerDeclaresNoGateOfItsOwn(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(golden.Root(), "internal", "agentstdio", "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("扫不到包源码：%v（%d 个文件）", err, len(files))
	}
	scanned := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读 %s：%v", path, err)
		}
		scanned++
		for number, line := range strings.Split(string(data), "\n") {
			if !strings.Contains(line, "DEPLOYFIX_") {
				continue
			}
			if !strings.HasPrefix(strings.TrimSpace(line), "//") {
				t.Errorf("%s:%d 出现了非注释的 DEPLOYFIX_（本层没有危险原语 ⇒ 不许造闸门）：%s",
					filepath.Base(path), number+1, strings.TrimSpace(line))
			}
		}
	}
	if scanned < 4 {
		t.Fatalf("只扫到 %d 个非测试源文件（包形状变了？）", scanned)
	}
}

// TestForwardedGateFamilyIsUnchanged 本层**转发**的闸门必须仍是既有家族的那几个名字。
//
// 判据：名字属于家族 `DEPLOYFIX_*_ALLOW_*`，且与 `internal/capabilities` /
// `internal/toolchain` / `internal/intake` 里的**逐字节相同**（同一根原语只有一个名字）。
func TestForwardedGateFamilyIsUnchanged(t *testing.T) {
	names := []string{
		capabilities.EnvAllowContainer,
		capabilities.EnvAllowLocalHTTP,
		toolchain.EnvAllowProbe,
		intake.EnvAllowSubprocess,
	}
	for _, name := range names {
		if !strings.HasPrefix(name, "DEPLOYFIX_") || !strings.Contains(name, "_ALLOW_") {
			t.Errorf("闸门名不属于家族（DEPLOYFIX_*_ALLOW_*）：%q", name)
		}
		if strings.Contains(name, "AGENTSTDIO") {
			t.Errorf("本层不许有自己的闸门：%q", name)
		}
	}
}

// TestGateEnvClosedStillAssembles 闸门读取全空时装配照常成功、且读取原样转发。
//
// 本层**不判**任何闸门（没有原语），所以"关着时零落痕"这条判据属于
// `internal/capabilities` / `internal/toolchain` 自己的守卫（各自原语上的哨兵）；
// 这里只钉"转发入口缺了/关着不会把装配搞坏，也不会自己伪造一个开值"。
func TestGateEnvClosedStillAssembles(t *testing.T) {
	deps := agentstdio.System(agentstdio.SystemOptions{
		Version: "9.9.9",
		Stdin:   strings.NewReader(""),
		Stdout:  io.Discard,
		Stderr:  io.Discard,
		GateEnv: func(string) string { return "" },
	})
	for _, name := range []string{
		capabilities.EnvAllowContainer,
		capabilities.EnvAllowLocalHTTP,
		toolchain.EnvAllowProbe,
		intake.EnvAllowSubprocess,
	} {
		if value := deps.GateEnv(name); value != "" {
			t.Errorf("全空环境下 %s 必须读到空串，拿到 %q", name, value)
		}
	}
}
