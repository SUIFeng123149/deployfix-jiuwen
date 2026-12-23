package cli

// fanout_budget_test.go —— D15（v0.56.181）：多目标并行**必须有上界**。
//
// 现场：`remote deploy a,b,c` 里任何一台卡住（ssh 连上了不说话 / 远端 agent 不吐事件），
// `wg.Wait()` 就永远不返回 —— 另外几台已经跑完的结果也拿不回来，用户只能 Ctrl-C。
//
// 判据两条：
//  ① 卡住的那条路**必须返回**（不返回 = 用户被挂死，正是要修的东西）；
//  ② 已经跑完的那几台**结果不能丢**（把它们一起丢掉等于把"上界"做成了"全盘失败"）。

import (
	"sync"
	"testing"
	"time"

	"deployfix/src/internal/connections"
)

// TestFanoutReturnsWhenOneTargetHangs 一台卡死时整条命令仍要返回，且跑完的目标保留结果。
func TestFanoutReturnsWhenOneTargetHangs(t *testing.T) {
	// 把兜底调到 200ms：真等 2 小时不是判据，**到点会返回**才是（这条曾经把
	// `go test ./internal/cli` 挂到 600s 超时 —— 兜底是给生产用的，测试要能调小）。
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

// TestFanoutBudgetIsGenerousEnough 兜底时限必须**远大于**一次真实部署的量级。
//
// 这条看着像同义反复，但它挡的是"把兜底写成 30 秒"这种改动 —— 那会让正常的
// 拉镜像 + 起容器被判成超时，用户拿到一堆 UNKNOWN。
func TestFanoutBudgetIsGenerousEnough(t *testing.T) {
	if remoteDeployFanoutBudget < 30*time.Minute {
		t.Fatalf("兜底时限 %v 太短：正常部署会被误判成超时", remoteDeployFanoutBudget)
	}
}

var _ = sync.Mutex{}
