package verify_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/verify"
)

func TestSystemHasEveryInjectionPoint(t *testing.T) {
	deps := verify.System(verify.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"Run", deps.Run}, {"Which", deps.Which}, {"Connect", deps.Connect},
		{"HTTP", deps.HTTP}, {"FreePort", deps.FreePort}, {"Sleep", deps.Sleep},
		{"Monotonic", deps.Monotonic}, {"IsDir", deps.IsDir},
		{"NativeWindows", deps.NativeWindows}, {"PidAlive", deps.PidAlive},
		{"Kill", deps.Kill}, {"ServiceState", deps.ServiceState},
		{"IsElevated", deps.IsElevated}, {"PlanInstall", deps.PlanInstall},
		{"ResolveCompose", deps.ResolveCompose}, {"Getenv", deps.Getenv},
	}
	if len(checks) != verify.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), verify.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := verify.System(verify.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *verify.Deps)
	}{
		{"Run", func(d *verify.Deps) { d.Run = nil }},
		{"Which", func(d *verify.Deps) { d.Which = nil }},
		{"Connect", func(d *verify.Deps) { d.Connect = nil }},
		{"HTTP", func(d *verify.Deps) { d.HTTP = nil }},
		{"FreePort", func(d *verify.Deps) { d.FreePort = nil }},
		{"Sleep", func(d *verify.Deps) { d.Sleep = nil }},
		{"Monotonic", func(d *verify.Deps) { d.Monotonic = nil }},
		{"IsDir", func(d *verify.Deps) { d.IsDir = nil }},
		{"NativeWindows", func(d *verify.Deps) { d.NativeWindows = nil }},
		{"PidAlive", func(d *verify.Deps) { d.PidAlive = nil }},
		{"Kill", func(d *verify.Deps) { d.Kill = nil }},
		{"ServiceState", func(d *verify.Deps) { d.ServiceState = nil }},
		{"IsElevated", func(d *verify.Deps) { d.IsElevated = nil }},
		{"PlanInstall", func(d *verify.Deps) { d.PlanInstall = nil }},
		{"ResolveCompose", func(d *verify.Deps) { d.ResolveCompose = nil }},
		{"Getenv", func(d *verify.Deps) { d.Getenv = nil }},
	}
	if len(drops) != verify.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), verify.InjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			deps := base
			drop.drop(&deps)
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
					message = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			deps.Require()
		}()
	}
}

func TestGateConstantsAreByteIdentical(t *testing.T) {
	if verify.EnvAllowSubprocess != tools.EnvAllowSubprocess {
		t.Errorf("子进程闸门名不一致：verify=%q tools=%q",
			verify.EnvAllowSubprocess, tools.EnvAllowSubprocess)
	}
	if verify.EnvAllowSubprocess != k8senv.EnvAllowSubprocess {
		t.Errorf("子进程闸门名不一致：verify=%q k8senv=%q",
			verify.EnvAllowSubprocess, k8senv.EnvAllowSubprocess)
	}
}

func TestGateClosedNeverTouchesPrimitives(t *testing.T) {
	verify.ResetSentinels()
	deps := verify.System(verify.SystemOptions{GateEnv: func(string) string { return "" }})

	if _, _, err := verify.VerifyCompose(deps, "/proj", nil, nil, nil, true); err == nil {
		t.Error("闸门关着时 VerifyCompose 没有如实回错")
	} else if !strings.Contains(err.Error(), verify.EnvAllowSubprocess) {
		t.Errorf("闸门关着的错误没有点名环境变量：%v", err)
	}
	if _, err := verify.PortReachable(deps, 8080, "127.0.0.1", 1.0); err == nil {
		t.Error("闸门关着时 PortReachable 没有如实回错")
	}
	if _, err := verify.HTTPStatus(deps, 8080, "/", 1.0); err == nil {
		t.Error("闸门关着时 HTTPStatus 没有如实回错")
	}
	if _, err := verify.FreeHostPort(deps); err == nil {
		t.Error("闸门关着时 FreeHostPort 没有如实回错")
	}
	if _, err := k8senv.System(k8senv.SystemOptions{
		GateEnv: func(string) string { return "" }}).Run([]string{"kind", "version"}, 10); err == nil {
		t.Error("闸门关着时 k8senv.Run 没有如实回错")
	}
	if calls := verify.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
	if calls := verify.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却发了 %d 次网络调用（落痕哨兵）", calls)
	}
	if calls := k8senv.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（k8senv 落痕哨兵）", calls)
	}
}

func TestGateOpenUsesPrimitives(t *testing.T) {
	openEnv := func(string) string { return "1" }
	if verify.GateClosedSubprocess(openEnv) || verify.GateClosedNetwork(openEnv) {
		t.Fatal("闸门开着却仍报关着")
	}
	if verify.GateClosedSubprocess(func(string) string { return "" }) != true {
		t.Fatal("闸门关着却没报关着")
	}
	reached := []string{}
	deps := verify.Deps{
		Run: func(argv []string, cwd string, timeoutSeconds int) (*verify.RunResult, error) {
			reached = append(reached, "run")
			return &verify.RunResult{Code: 0}, nil
		},
		Which:   func(string) string { return "" },
		Connect: func(string, int, float64) error { reached = append(reached, "connect"); return nil },
		HTTP: func() verify.HTTPDoer {
			reached = append(reached, "http")
			return &probeDoer{reached: &reached}
		},
		FreePort:      func() (int, error) { reached = append(reached, "freeport"); return 1, nil },
		Sleep:         func(float64) {},
		Monotonic:     func() float64 { return 0 },
		IsDir:         func(string) bool { return false },
		NativeWindows: func() bool { return false },
		PidAlive:      func(int) bool { return true },
		Kill:          func(int) error { return nil },
		ServiceState:  func(string) (string, bool) { return "RUNNING", true },
		IsElevated:    func() (bool, bool) { return false, false },
		PlanInstall: func(string, string, string, bool, string) (verify.WindowsPlan, error) {
			return verify.WindowsPlan{Mechanism: verify.MechanismSCM}, nil
		},
		ResolveCompose: func() []string { return []string{"docker", "compose"} },
		Getenv:         func(string) string { return "" },
	}
	deps.Require()
	if _, err := deps.Run([]string{"x"}, "", 1); err != nil {
		t.Fatalf("假 Run 出错：%v", err)
	}
	if _, err := verify.PortReachable(deps, 8080, "127.0.0.1", 1.0); err != nil {
		t.Fatalf("假 Connect 出错：%v", err)
	}
	if _, err := verify.HTTPStatus(deps, 8080, "/", 1.0); err != nil {
		t.Fatalf("假 HTTP 出错：%v", err)
	}
	if _, err := verify.FreeHostPort(deps); err != nil {
		t.Fatalf("假 FreePort 出错：%v", err)
	}
	want := map[string]bool{"run": false, "connect": false, "http": false, "freeport": false}
	for _, name := range reached {
		if _, known := want[name]; known {
			want[name] = true
		}
	}
	for name, hit := range want {
		if !hit {
			t.Errorf("闸门开着时原语 %s 没被走到", name)
		}
	}
}

type probeDoer struct {
	reached *[]string
}

func (d *probeDoer) Open(string, float64) (int, error) {
	*d.reached = append(*d.reached, "open")
	return 200, nil
}
