package k8senv_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/k8senv"
)

func TestSystemHasEveryInjectionPoint(t *testing.T) {
	deps := k8senv.System(k8senv.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"Which", deps.Which}, {"Run", deps.Run}, {"GateEnv", deps.GateEnv},
	}
	if len(checks) != k8senv.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), k8senv.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := k8senv.System(k8senv.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *k8senv.Deps)
	}{
		{"Which", func(d *k8senv.Deps) { d.Which = nil }},
		{"Run", func(d *k8senv.Deps) { d.Run = nil }},
		{"GateEnv", func(d *k8senv.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != k8senv.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), k8senv.InjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			deps := base
			drop.drop(&deps)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假结论的入口）", drop.name)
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
			deps.Require()
		}()
	}
}

func TestGateClosedNeverStartsProcess(t *testing.T) {
	k8senv.ResetSentinels()
	deps := k8senv.System(k8senv.SystemOptions{GateEnv: func(string) string { return "" }})
	if !k8senv.GateClosed(func(string) string { return "" }) {
		t.Fatal("闸门关着却没报关着")
	}
	if k8senv.GateClosed(func(string) string { return "1" }) {
		t.Fatal("闸门开着却没报开着")
	}
	if _, err := deps.Run([]string{"kind", "version"}, 10); err == nil {
		t.Error("闸门关着时 Run 没有如实回错")
	} else if !strings.Contains(err.Error(), k8senv.EnvAllowSubprocess) {
		t.Errorf("闸门关着的错误没有点名环境变量：%v", err)
	}
	if _, err := k8senv.ClusterPlan(deps, map[string]any{
		"mirror": map[string]any{},
	}); err == nil {
		t.Log("（本机没装 kind，ClusterPlan 未触到子进程原语）")
	}
	if calls := k8senv.ExternalCalls(); calls != 0 {
		t.Errorf("闸门关着却起了 %d 个进程（落痕哨兵）", calls)
	}
}

func TestGateOpenUsesPrimitive(t *testing.T) {
	reached := 0
	deps := k8senv.Deps{
		Which: func(string) string { return "/usr/local/bin/kind" },
		Run: func(argv []string, timeoutSeconds int) (*k8senv.RunResult, error) {
			reached++
			if len(argv) > 1 && argv[1] == "version" {
				return &k8senv.RunResult{Code: 0, Output: "kind v0.24.0 go1.22.4 linux/amd64"}, nil
			}
			return &k8senv.RunResult{Code: 0, Output: "kind\n"}, nil
		},
		GateEnv: func(string) string { return "1" },
	}
	deps.Require()
	plan, err := k8senv.ClusterPlan(deps, map[string]any{})
	if err != nil {
		t.Fatalf("ClusterPlan 出错：%v", err)
	}
	if reached == 0 {
		t.Error("闸门开着时子进程原语没有被走到")
	}
	if plan.KindVersion != "v0.24.0" {
		t.Errorf("kind 版本没拿到：%q", plan.KindVersion)
	}
	if len(plan.Clusters) != 1 || plan.Clusters[0] != "kind" {
		t.Errorf("已有集群没解析对：%v", plan.Clusters)
	}
}
