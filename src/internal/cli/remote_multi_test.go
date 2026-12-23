package cli_test

// `remote deploy` 多目标（v0.56.154）：逗号分隔的名字 ⇒ 并行跑，单名那条路一个字节不动。
//
// 这一组钉四件事：① 名字拆分/去重；② 真的并行（墙钟）；③ 一个失败就算整体失败，
// 且失败原因照实写进汇总；④ 审批排队（两个目标的 Decide 不许同时进行）。

import (
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"deployfix/src/internal/cli"
	"deployfix/src/internal/connections"
)

func multiDeployDeps(t *testing.T, results map[string]connections.RemoteDeployResult,
	delay time.Duration) cli.Deps {
	t.Helper()
	deps := systemForTest(t)
	deps.RemoteGet = func(name string) (connections.Entry, error) { return trackSEntry(name, ""), nil }
	deps.RemoteDeploy = func(entry connections.Entry,
		_ connections.DeployOptions) connections.RemoteDeployResult {
		time.Sleep(delay)
		result, ok := results[entry.Name]
		if !ok {
			return connections.RemoteDeployResult{State: "ERROR", Error: "没有准备的结局"}
		}
		result.Name = entry.Name
		return result
	}
	return deps
}

func doneResult() connections.RemoteDeployResult {
	return connections.RemoteDeployResult{SessionID: "s1", State: "HARVEST",
		Events: []map[string]any{}, Approvals: []map[string]any{}, Bootstrap: map[string]any{}, Replayable: true}
}

// TestRemoteDeployManyRunsInParallel 两台各 250ms ⇒ 总耗时不该接近 500ms。
func TestRemoteDeployManyRunsInParallel(t *testing.T) {
	deps := multiDeployDeps(t, map[string]connections.RemoteDeployResult{
		"prod-a": doneResult(), "prod-b": doneResult(),
	}, 250*time.Millisecond)
	started := time.Now()
	code, out, _ := runCommandForTest(t, deps, "remote", "deploy", "prod-a,prod-b", "/srv/app")
	elapsed := time.Since(started)
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if elapsed > 450*time.Millisecond {
		t.Fatalf("两个目标没有并行：耗时 %v", elapsed)
	}
	if !strings.Contains(out, "2 个目标：2 成功 / 0 失败") {
		t.Fatalf("汇总不对：%q", out)
	}
	if !strings.Contains(out, "✓ prod-a") || !strings.Contains(out, "✓ prod-b") {
		t.Fatalf("汇总没有逐目标列出来：%q", out)
	}
}

// TestRemoteDeployManyFailsAsAWhole 一台失败 ⇒ 整体非 0，且失败原因照实进汇总。
func TestRemoteDeployManyFailsAsAWhole(t *testing.T) {
	deps := multiDeployDeps(t, map[string]connections.RemoteDeployResult{
		"prod-a": doneResult(),
		"prod-b": {State: "ERROR", Error: "远端通道已关闭", Replayable: true},
	}, 0)
	code, out, _ := runCommandForTest(t, deps, "remote", "deploy", "prod-a,prod-b", "/srv/app")
	if code != cli.ExitBusiness {
		t.Fatalf("一台失败也该整条非 0：code=%d out=%q", code, out)
	}
	if !strings.Contains(out, "1 成功 / 1 失败") {
		t.Fatalf("汇总不对：%q", out)
	}
	if !strings.Contains(out, "✗ prod-b") || !strings.Contains(out, "远端通道已关闭") {
		t.Fatalf("失败原因没写进汇总：%q", out)
	}
}

// TestRemoteDeployManyResolvesEveryNameFirst 名字写错 ⇔ 一台都不开跑（远端部署要动别人的机器）。
func TestRemoteDeployManyResolvesEveryNameFirst(t *testing.T) {
	deps := systemForTest(t)
	var deployed atomic.Int32
	deps.RemoteGet = func(name string) (connections.Entry, error) {
		if name == "typo" {
			return connections.Entry{}, &connections.Error{Message: "没有这个目标：typo"}
		}
		return trackSEntry(name, ""), nil
	}
	deps.RemoteDeploy = func(connections.Entry, connections.DeployOptions) connections.RemoteDeployResult {
		deployed.Add(1)
		return doneResult()
	}
	code, out, _ := runCommandForTest(t, deps, "remote", "deploy", "prod-a,typo", "/srv/app")
	if code != cli.ExitBusiness || !strings.Contains(out, "没有这个目标：typo") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if deployed.Load() != 0 {
		t.Fatalf("有一个名字打错了，却已经把 %d 台点着了", deployed.Load())
	}
}

// TestRemoteDeployManySerialisesApprovals 两台同时问审批 ⇒ 同一时刻只许一个在问。
func TestRemoteDeployManySerialisesApprovals(t *testing.T) {
	deps := multiDeployDeps(t, map[string]connections.RemoteDeployResult{
		"prod-a": doneResult(), "prod-b": doneResult(),
	}, 0)
	// 计数必须放在 **SetupPrompt 里**：那才是「真正在问人」的那一段，它整段在审批锁内。
	// 放在 Decide 外面数到的是「两个 goroutine 都在等锁」—— 那正是应有的行为，不是 bug。
	var inside atomic.Int32
	peak := atomic.Int32{}
	deps.SetupPrompt = func(string, io.Writer) string {
		n := inside.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		inside.Add(-1)
		return "y"
	}
	deps.RemoteDeploy = func(entry connections.Entry,
		options connections.DeployOptions) connections.RemoteDeployResult {
		time.Sleep(20 * time.Millisecond) // 让两边几乎同时来问
		for index := 0; index < 3; index++ {
			if options.Decide == nil || !options.Decide(map[string]any{"tier": 1}) {
				t.Errorf("%s 的审批没放行", entry.Name)
			}
		}
		return doneResult()
	}
	code, out, _ := runCommandForTest(t, deps, "remote", "deploy", "prod-a,prod-b", "/srv/app")
	if code != cli.ExitOK {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if peak.Load() > 1 {
		t.Fatalf("审批没有排队：峰值 %d 个目标同时在问", peak.Load())
	}
}
