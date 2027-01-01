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
	if system.Version != "9.9.9" {
		t.Errorf("Version 没有被原样接上：%q", system.Version)
	}
	// `Clock` 的两件事都在（结构体非 nil 不等于两个方法非 nil）。
	if system.Clock.Now == nil || system.Clock.Sleep == nil {
		t.Error("Clock 的 Now / Sleep 必须都接上")
	}
}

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

func TestSystemRejectsEmptyVersion(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Version 为空时 System 必须 panic")
		}
	}()
	agentstdio.System(agentstdio.SystemOptions{GateEnv: func(string) string { return "" }})
}

func TestSystemSmoke(t *testing.T) {
	if err := agentstdio.SystemSmoke(); err != nil {
		t.Fatalf("生产装配自检失败：%v", err)
	}
}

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
