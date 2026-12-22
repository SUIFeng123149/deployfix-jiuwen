package verify_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/verify"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺 Connect 会把"探不了"当成"端口 CLOSED"），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"（§10.4 第 69 条）。

// TestSystemHasEveryInjectionPoint 生产装配 16 项逐项非 nil。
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

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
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

// TestGateConstantsAreByteIdentical 闸门常量**逐字节相同**（重复的常量要么收口、要么加守卫）。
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

// TestGateClosedNeverTouchesPrimitives 闸门关着时**一个进程都不起、一次连接都不发**。
//
// **判据是落痕哨兵**（不是"返回值长什么样"）：把闸门判定从生产原语上摘掉，
// 这条立刻红 —— 而它红的时候**不会真的碰到机器**（哨兵在真起进程/真连接之前就 +1）。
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

// TestGateOpenUsesPrimitives 闸门**开着**时走的是注入的真原语（证明闸门不是写死的）。
//
// 这里注入**自己的假原语**（真起进程/真探端口会碰机器，验收纪律见 §10.4 第 55 条），
// 断言"原语被调到了" —— 与 `internal/tools` 的同名单测同一手法。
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
