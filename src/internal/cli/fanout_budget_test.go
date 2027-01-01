package cli

import (
	"sync"
	"testing"
	"time"

	"deployfix/src/internal/connections"
)

// TestFanoutReturnsWhenOneTargetHangs 一台卡死时整条命令仍要返回，且跑完的目标保留结果。
func TestFanoutReturnsWhenOneTargetHangs(t *testing.T) {
	restore := remoteDeployFanoutBudget
	remoteDeployFanoutBudget = 200 * time.Millisecond
	t.Cleanup(func() { remoteDeployFanoutBudget = restore })
	release := make(chan struct{})
	defer close(release) // 测试结束时放掉那个卡住的 goroutine（不留在进程里）
	deps := Deps{
		RemoteDeploy: func(entry connections.Entry,
			options connections.DeployOptions) connections.RemoteDeployResult {
			if entry.Name == "slow" {
				<-release
				return connections.RemoteDeployResult{Name: "slow", State: "DONE"}
			}
			return connections.RemoteDeployResult{Name: entry.Name, State: "HARVEST"}
		},
	}
	entries := []connections.Entry{{Name: "fast", Host: "h1"}, {Name: "slow", Host: "h2"}}

	done := make(chan []remoteDeployOutcome, 1)
	go func() {
		done <- runRemoteDeployFanout(deps, entries,
			func(string, Deps) connections.DeployOptions { return connections.DeployOptions{} })
	}()
	select {
	case outcomes := <-done:
		if len(outcomes) != 2 {
			t.Fatalf("结局条数 %d，期望 2", len(outcomes))
		}
		byName := map[string]remoteDeployOutcome{}
		for _, outcome := range outcomes {
			byName[outcome.Name] = outcome
		}
		if got := byName["fast"]; !got.Result.OK() {
			t.Fatalf("跑完的那台结果丢了：%+v", got)
		}
		if got := byName["slow"]; got.Result.State != "UNKNOWN" {
			t.Fatalf("卡住那台应当记成 UNKNOWN（而不是假装成功/失败）：%+v", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("有一台卡住时整条命令没有返回（D15 又回来了：wg.Wait 无上界）")
	}
}

func TestFanoutBudgetIsGenerousEnough(t *testing.T) {
	if remoteDeployFanoutBudget < 30*time.Minute {
		t.Fatalf("兜底时限 %v 太短：正常部署会被误判成超时", remoteDeployFanoutBudget)
	}
}

var _ = sync.Mutex{}
