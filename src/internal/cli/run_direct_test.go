package cli_test

import (
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/cli"
)

// directConfig 造一份带 `[deploy].executor` 的配置。
func directConfig(value string) map[string]any {
	return map[string]any{"deploy": map[string]any{"mode": "auto", "executor": value}}
}

// runUpWith 跑一次 `up`，返回退出码与 stdout。
func runUpWith(t *testing.T, appConfig map[string]any, argv ...string) (int, string) {
	t.Helper()
	deps, _ := diagnoseDeps(t, "compose")
	deps.LoadConfig = func() (map[string]any, error) { return appConfig, nil }
	code, out, _ := runCommandForTest(t, deps, argv...)
	return code, out
}

// installDirectRecorder 把 `DirectRun` 换成记录器（返回"被调到了吗"）。
func installDirectRecorder(t *testing.T, appConfig map[string]any) (cli.Deps, *bool) {
	t.Helper()
	deps, _ := diagnoseDeps(t, "compose")
	deps.LoadConfig = func() (map[string]any, error) { return appConfig, nil }
	called := false
	deps.DirectRun = func(cli.DirectRunOptions) int {
		called = true
		return cli.ExitOK
	}
	return deps, &called
}

func TestUpWithDirectExecutorSkipsAgentSession(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	deps.LoadConfig = func() (map[string]any, error) { return directConfig("direct"), nil }
	directCalls := 0
	deps.DirectRun = func(opts cli.DirectRunOptions) int {
		directCalls++
		if opts.Profile == nil || opts.Profile.DeployMethod != "compose" {
			t.Errorf("交给 DirectRun 的画像不对：%+v", opts.Profile)
		}
		return cli.ExitOK
	}
	code, out, _ := runCommandForTest(t, deps, "up", "--yes", "/tmp/proj")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if directCalls != 1 {
		t.Fatalf("executor=direct 的 up 该调一次 DirectRun，实际 %d 次", directCalls)
	}
	if rec.has("AgentSessionStart") || rec.has("AgentSessionRun") {
		t.Fatalf("确定性档**不许**起会话（那就是在调模型）：%v", rec.touched)
	}
}

func TestUpWithoutDirectExecutorKeepsAgentPath(t *testing.T) {
	for _, appConfig := range []map[string]any{
		{"deploy": map[string]any{"mode": "auto"}}, // 缺键 = 默认 agent
		directConfig("agent"),
	} {
		deps, rec := diagnoseDeps(t, "compose")
		deps.LoadConfig = func() (map[string]any, error) { return appConfig, nil }
		directCalls := 0
		deps.DirectRun = func(cli.DirectRunOptions) int { directCalls++; return cli.ExitOK }
		code, out, _ := runCommandForTest(t, deps, "up", "--yes", "/tmp/proj")
		if code != cli.ExitOK {
			t.Fatalf("配置 %v：退出码 %d：%q", appConfig, code, out)
		}
		if directCalls != 0 {
			t.Fatalf("配置 %v：默认路径**不许**碰 DirectRun（实际 %d 次）", appConfig, directCalls)
		}
		if !rec.has("AgentSessionStart") || !rec.has("AgentSessionRun") {
			t.Fatalf("配置 %v：默认路径必须照旧起会话：%v", appConfig, rec.touched)
		}
	}
}

func TestDiagnoseIgnoresDirectExecutor(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	deps.LoadConfig = func() (map[string]any, error) { return directConfig("direct"), nil }
	directCalls := 0
	deps.DirectRun = func(cli.DirectRunOptions) int { directCalls++; return cli.ExitOK }
	code, out, _ := runCommandForTest(t, deps, "diagnose", "/tmp/proj")
	if code != cli.ExitOK {
		t.Fatalf("退出码 %d：%q", code, out)
	}
	if directCalls != 0 {
		t.Fatal("diagnose 是排障语义，不该被折进确定性部署档")
	}
	if !rec.has("AgentSessionRun") {
		t.Fatalf("diagnose 必须走原路：%v", rec.touched)
	}
}

func TestBadExecutorValueIsLoudAndRunsNothing(t *testing.T) {
	deps, rec := diagnoseDeps(t, "compose")
	deps.LoadConfig = func() (map[string]any, error) { return directConfig("direkt"), nil }
	directCalls := 0
	deps.DirectRun = func(cli.DirectRunOptions) int { directCalls++; return cli.ExitOK }
	code, out, _ := runCommandForTest(t, deps, "up", "--yes", "/tmp/proj")
	if code != cli.ExitBusiness {
		t.Fatalf("拼错的 executor 必须非 0，实际 %d：%q", code, out)
	}
	if !strings.Contains(out, "direkt") {
		t.Fatalf("报错该带原值：%q", out)
	}
	if directCalls != 0 || rec.has("AgentSessionRun") || rec.has("AgentSessionStart") {
		t.Fatal("配置写错时两条执行路径都不许走（静默回落 agent = 用户以为没花 token）")
	}
}

func TestMissingDirectRunFailsAssemblyLoudly(t *testing.T) {
	deps := systemForTest(t)
	deps.DirectRun = nil
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("缺 DirectRun 时 Require() 必须 panic（装配错误不许静默）")
		}
		if !strings.Contains(fmt.Sprint(recovered), "DirectRun") {
			t.Fatalf("panic 文案该点名 DirectRun：%v", recovered)
		}
	}()
	deps.Require()
}
