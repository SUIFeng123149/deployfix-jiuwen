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

func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := envfingerprint.System(envfingerprint.SystemOptions{
		GateEnv: func(string) string { return "" },
		Environ: func(string) string { return "" },
	})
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

func TestGateClosedNeverStartsProcess(t *testing.T) {
	envfingerprint.ResetExternalCalls()
	deps := envfingerprint.System(envfingerprint.SystemOptions{
		GateEnv: func(string) string { return "" }, // 全空 = 闸门关着
		Environ: os.Getenv,
	})

	if value := deps.Capture([]string{"docker", "--version"}, 5); value != nil {
		t.Errorf("闸门关着时 Capture 该给 nil，实际 %q", *value)
	}
	fingerprint := envfingerprint.CollectEnv(deps)
	if fingerprint.DockerVersion != nil || fingerprint.ComposeVersion != nil ||
		fingerprint.KubectlVersion != nil || fingerprint.HelmVersion != nil {
		t.Errorf("闸门关着时版本字段该为空：%v", fingerprint.ToDict())
	}
	if len(fingerprint.PortsInUse) != 0 {
		t.Errorf("闸门关着时监听端口该为空，实际 %v", fingerprint.PortsInUse)
	}
	if fingerprint.System == nil || *fingerprint.System == "" {
		t.Errorf("平台事实不该被闸门挡住：%v", fingerprint.System)
	}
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

func TestGateOpenUsesInjectedPrimitives(t *testing.T) {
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
