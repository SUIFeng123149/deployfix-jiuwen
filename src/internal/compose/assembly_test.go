package compose_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/compose"
)

func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := compose.System(compose.SystemOptions{})
	checks := []struct {
		name  string
		value any
		bad   bool
	}{
		{"Which", deps.Which, deps.Which == nil},
		{"Run", deps.Run, deps.Run == nil},
		{"Now", deps.Now, deps.Now == nil},
		{"GateEnv", deps.GateEnv, deps.GateEnv == nil},
	}
	for _, check := range checks {
		if check.bad {
			t.Errorf("生产装配缺 %s（%T）", check.name, check.value)
		}
	}
	if compose.GateClosedProbe(nil) != compose.GateClosedProbe(func(string) string { return "" }) {
		t.Error("GateClosedProbe 对 nil/空 getenv 应当给同一个结论（都关着）")
	}
}

func TestSystemRequiresEveryInjectionPoint(t *testing.T) {
	drops := []struct {
		name string
		drop func(deps *compose.Deps)
	}{
		{"Which", func(d *compose.Deps) { d.Which = nil }},
		{"Run", func(d *compose.Deps) { d.Run = nil }},
		{"Now", func(d *compose.Deps) { d.Now = nil }},
		{"GateEnv", func(d *compose.Deps) { d.GateEnv = nil }},
	}
	for _, item := range drops {
		t.Run(item.name, func(t *testing.T) {
			deps := compose.System(compose.SystemOptions{})
			item.drop(&deps)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("缺 %s 时 Require() 应当 panic（装配缺口不许静默降级）", item.name)
				}
				text, ok := recovered.(string)
				if !ok || !strings.Contains(text, item.name) {
					t.Fatalf("panic 文案必须点名 %s，实际：%v", item.name, recovered)
				}
			}()
			deps.Require()
		})
	}
}

func TestGateClosedNeverStartsProcess(t *testing.T) {
	deps := compose.System(compose.SystemOptions{GateEnv: func(string) string { return "" }})
	compose.ResetProbeCalls()
	compose.InvalidateCache()

	// 原语自己也不许被绕过：直接问它要一个不存在的命令，也必须以"闸门关着"回绝。
	if _, _, err := deps.Run([]string{"docker", "compose", "version"}, time.Second); !errors.Is(err, compose.ErrSubprocessGateClosed) {
		t.Fatalf("闸门关着时生产 Run 应当回 ErrSubprocessGateClosed，实际 %v", err)
	}
	if text := compose.ErrSubprocessGateClosed.Error(); !strings.Contains(text, compose.EnvAllowSubprocess) {
		t.Errorf("错误文案必须点名闸门（%s），实际：%s", compose.EnvAllowSubprocess, text)
	}
	cmd := deps.ResolveCompose(nil)
	if strings.Join(cmd, " ") != strings.Join(compose.DefaultCompose, " ") {
		t.Errorf("闸门关着时应当回落默认命令 %v，实际 %v", compose.DefaultCompose, cmd)
	}
	if reason := compose.CachedReason(); !strings.Contains(reason, "未探测到 compose") {
		t.Errorf("闸门关着时的说明应当是参考实现那条既有文案，实际 %q", reason)
	}
	if calls := compose.ProbeCalls(); calls != 0 {
		t.Errorf("闸门关着时起了 %d 次子进程（落痕哨兵响了）", calls)
	}
	if probe, err := deps.ProbeCompose(compose.ProbeOptions{Timeout: time.Second}); err != nil || probe.Detected {
		t.Errorf("闸门关着时不该探到 compose：probe=%+v err=%v", probe, err)
	}
	if !compose.GateClosedProbe(func(string) string { return "" }) {
		t.Error("GateClosedProbe 应当如实回答「关着」")
	}
	if compose.GateClosedProbe(func(name string) string {
		if name == compose.EnvAllowSubprocess {
			return "1"
		}
		return ""
	}) {
		t.Error("GateClosedProbe 应当认得 `1` 这个开关")
	}
}

func TestGateOpenUsesInjectedPrimitives(t *testing.T) {
	openGate := func(name string) string {
		if name == compose.EnvAllowSubprocess {
			return "1"
		}
		return ""
	}
	ran := []string{}
	which := func(name string) string { return "/usr/bin/" + name }
	deps := compose.System(compose.SystemOptions{
		GateEnv: openGate,
		Which:   which,
		Run: func(argv []string, timeout time.Duration) (int, string, error) {
			ran = append(ran, strings.Join(argv, " "))
			return 0, "Docker Compose version v2.24.5", nil
		},
	})
	compose.ResetProbeCalls()
	compose.InvalidateCache()
	probe, err := deps.ProbeCompose(compose.ProbeOptions{Timeout: 20 * time.Second})
	if err != nil {
		t.Fatalf("闸门开着时不该报错：%v", err)
	}
	if !probe.Detected || probe.Version != "2.24.5" {
		t.Errorf("闸门开着时应当探到 2.24.5，实际 %+v", probe)
	}
	if len(ran) != 1 || ran[0] != "docker compose version --short" {
		t.Errorf("应当只跑第一条探测命令，实际 %v", ran)
	}
	if calls := compose.ProbeCalls(); calls != 0 {
		t.Errorf("走的是**注入的**原语（不是生产的 systemRun），落痕哨兵不该涨，实际 %d", calls)
	}
	prod := compose.System(compose.SystemOptions{GateEnv: openGate,
		Which: func(string) string { return "" }})
	compose.ResetProbeCalls()
	if _, err := prod.ProbeCompose(compose.ProbeOptions{Timeout: time.Second}); err != nil {
		t.Fatalf("闸门开着时不该报错：%v", err)
	}
	if calls := compose.ProbeCalls(); calls != 0 {
		t.Errorf("`which` 落空时不该跑命令（落痕哨兵应当还是 0），实际 %d", calls)
	}
}
