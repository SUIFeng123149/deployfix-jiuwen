package cli

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/connections"
	"deployfix/src/internal/pytext"
)

// ── `remote deploy` 多目标并行（v0.56.154 · CURRENT.md 下一轮候选 ②）──────────────
//
// 现状是「一次一台」：`remote deploy {name} {location}` 只认一个连接名。这里让 `name`
// 支持逗号分隔（`prod-a,prod-b`），多于一个就**并行**跑，单名那条路一个字节都不动 ——
// 根命令树被守卫冻着（`internal/cli/testdata/command_tree.json` 逐字段比对），所以
// 不新增子命令、也不新增 flag：只把同一个位置参数当列表用。
//
// 三条纪律：
//  ① **输出不串行**：每个目标一个带前缀的写者（`[name] `），整行原子写，
//     否则并发事件会糊成一行；
//  ② **审批必须排队**：远端审批要读 stdin（`SetupPrompt`），两个 goroutine 同时读会把
//     一次输入喂给错的目标 —— 所以 Decide 整段加锁，一个目标问完再轮到下一个；
//  ③ **判据不放松**：全部成功才 `ExitOK`；任何一个失败就是 `ExitBusiness`，
//     并把失败原因原样列在汇总里（不吞、不折算成"部分成功"）。

// remoteDeployNames 把 `remote deploy` 的 name 拆成目标列表。
//
// 逗号是唯一分隔符；空白去掉、空项丢掉、重复只留第一次出现（同名跑两遍没有意义，
// 而且会并发抢同一份远端目录）。
func remoteDeployNames(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// remoteDeployOutcome 是一个目标的结局。
type remoteDeployOutcome struct {
	Name    string
	Result  connections.RemoteDeployResult
	Elapsed time.Duration
}

// prefixedWriter 把整行写原子化并加目标前缀。**按整次 Write 加锁**：writeConsole 每次
// 调用就是一行，所以并发目标的行不会互相插进对方的行中间。
type prefixedWriter struct {
	mu     *sync.Mutex
	inner  io.Writer
	prefix string
}

func (w *prefixedWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := io.WriteString(w.inner, w.prefix); err != nil {
		return 0, err
	}
	return w.inner.Write(data)
}

// runRemoteDeployFanout 并行跑多个目标并按名字排好序返回（顺序与并发无关，便于断言）。
//
// `build` 负责给每个目标造一份 options：调用方在里面挂 OnEvent / Say / Decide。
func runRemoteDeployFanout(
	deps Deps,
	entries []connections.Entry,
	build func(name string, target Deps) connections.DeployOptions,
) []remoteDeployOutcome {
	mu := &sync.Mutex{}
	out := make([]remoteDeployOutcome, len(entries))
	var wg sync.WaitGroup
	for index, entry := range entries {
		wg.Add(1)
		go func(index int, entry connections.Entry) {
			defer wg.Done()
			// 一个目标炸了不该连累另外几个：`RemoteDeploy` 里跑的是真 ssh / 真容器，
			// 任何一处 panic 都会让 `wg.Wait` 永远等不到 —— 另外几条已经部署到一半的目标
			// 连结果都拿不回来。兜住之后把它记成这个目标自己的失败。
			started := time.Now()
			defer func() {
				if recovered := recover(); recovered != nil {
					out[index] = remoteDeployOutcome{Name: entry.Name,
						Result: connections.RemoteDeployResult{
							State: "ERROR", Error: fmt.Sprint(recovered)},
						Elapsed: time.Since(started)}
				}
			}()
			target := deps
			target.Stdout = &prefixedWriter{mu: mu, inner: deps.Stdout, prefix: "[" + entry.Name + "] "}
			result := deps.RemoteDeploy(entry, build(entry.Name, target))
			out[index] = remoteDeployOutcome{Name: entry.Name, Result: result, Elapsed: time.Since(started)}
		}(index, entry)
	}
	// D15（v0.56.181）：`wg.Wait()` **没有上界** —— 只要有一台卡住（ssh 连上了不说话、
	// 或者远端 agent 不吐事件），整条命令就永远不返回，另外几台的结果也拿不回来。
	// 现在最多等 `remoteDeployFanoutBudget`；到点就把还没回来的目标记成"超时未回"并返回。
	//
	// 为什么是"记一笔再返回"而不是杀掉它们：这些 goroutine 里是真 ssh / 真容器，
	// 从外面硬杀会把半成品留在目标机上（比"慢"更糟）。用户拿到汇总后可以单独
	// `remote probe <名字>` 看那台现在什么状态 —— 这比"什么都没有"有用。
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(remoteDeployFanoutBudget):
		for index, entry := range entries {
			if out[index].Name == "" {
				out[index] = remoteDeployOutcome{Name: entry.Name,
					Result: connections.RemoteDeployResult{State: "UNKNOWN",
						Error: "等待超时：这条命令已经返回，但那台还在跑（用 `deployfix remote probe " +
							entry.Name + "` 看它现在什么状态）"},
					Elapsed: remoteDeployFanoutBudget}
			}
		}
	}
	return out
}

// remoteDeployFanoutBudget 多目标并行时的**整条命令**上限。
//
// 为什么是 2 小时：单台一次真实部署（拉镜像 + 起容器 + 验收）实测在几十分钟量级，
// 这里给足余量，只为兜住"永远不返回"那一档 —— 它是**兜底**，不是"催你快一点"。
// 要更严的时限请用单台的 `--idle-timeout`（那是"多久没事件算卡住"，语义不同）。
// 是 var 而不是 const：测试要把这个兜底调到毫秒级才能验"到点会返回"（否则一条单测要跑两小时 ——
// 实测踩到过：`go test ./internal/cli` 被这条挂到 600s 超时）。生产不改它。
var remoteDeployFanoutBudget = 2 * time.Hour

// remoteDeploySummaryLines 渲染多目标汇总（一个目标一行 + 一行总账）。
func remoteDeploySummaryLines(outcomes []remoteDeployOutcome) []string {
	lines := make([]string, 0, len(outcomes)+1)
	success, failed := 0, 0
	for _, outcome := range outcomes {
		if outcome.Result.OK() {
			success++
			lines = append(lines, "  ✓ "+outcome.Name+"  "+outcome.Result.State+"  "+remoteDeployElapsed(outcome.Elapsed))
			continue
		}
		failed++
		state := outcome.Result.State
		if state == "" {
			state = "未开始"
		}
		detail := outcome.Result.Error
		if detail == "" {
			detail = outcome.Result.Summary
		}
		line := "  ✗ " + outcome.Name + "  " + state + "  " + remoteDeployElapsed(outcome.Elapsed)
		if detail != "" {
			line += "：" + pytext.TruncateRunes(detail, remoteDeployDetailLimit)
		}
		lines = append(lines, line)
	}
	lines = append(lines, "  —— "+pyStr(int64(len(outcomes)))+" 个目标："+
		pyStr(int64(success))+" 成功 / "+pyStr(int64(failed))+" 失败")
	return lines
}

// remoteDeployElapsed 把耗时写成 `12.3s`（与单目标那行的时间口径一致）。
func remoteDeployElapsed(elapsed time.Duration) string {
	seconds := elapsed.Seconds()
	return pyStr(int64(seconds*10)/10) + "s"
}

// commandRemoteDeployMany 是多目标那条路：并行跑、按名字前缀直播、最后一张汇总表。
//
// 失败要**先解析再开跑**：一个名字打错就别把另外几台也点着了（远端部署要动别人的机器，
// 半途而废比根本没开始更糟）。
func commandRemoteDeployMany(deps Deps, values map[string][]string, names []string) int {
	location := firstValue(values, "location")
	mission := stringValue(values, "mission", "bringup")
	yes := flagValue(values, "yes")
	bootstrap := flagValue(values, "bootstrap")
	bundle := firstValue(values, "bundle")
	timeout := intValue(values, "timeout", 0)

	entries := make([]connections.Entry, 0, len(names))
	for _, name := range names {
		entry, err := deps.RemoteGet(name)
		if err != nil {
			writeConsole(deps, "✗ "+err.Error()+"\n")
			return ExitBusiness
		}
		entries = append(entries, entry)
	}

	// 审批串行化：两个目标同时问同一个 stdin，用户敲的那行会喂给错的目标。
	approvalMu := &sync.Mutex{}
	build := func(name string, target Deps) connections.DeployOptions {
		options := connections.NewDeployOptions(location)
		options.Mission = mission
		autoDeploy := mission != ""
		options.AutoDeploy = &autoDeploy
		options.Bootstrap = bootstrap
		options.Bundle = bundle
		options.ReadTimeoutS = float64(timeout)
		options.OnEvent = func(event map[string]any) { renderRemoteDeployEvent(target, event) }
		options.Say = func(message string) { writeConsole(target, message+"\n") }
		if yes {
			options.AutoAllowTier0 = true
		} else {
			options.Decide = func(params map[string]any) bool {
				approvalMu.Lock()
				defer approvalMu.Unlock()
				return remoteDeployDecide(target, params)
			}
		}
		return options
	}

	outcomes := runRemoteDeployFanout(deps, entries, build)

	if flagValue(values, "as_json") {
		rows := make([]any, 0, len(outcomes))
		for _, outcome := range outcomes {
			// 每个目标一条，键序照 `ToDict()` 的老口径，`name` 补在最后（多目标得知道这是谁）。
			rows = append(rows, outcome.Result.ToDict().Set("name", outcome.Name))
		}
		writeJSON(deps, rows)
	} else {
		for _, line := range remoteDeploySummaryLines(outcomes) {
			writeConsole(deps, line+"\n")
		}
	}

	for _, outcome := range outcomes {
		if !outcome.Result.OK() {
			return ExitBusiness
		}
	}
	return ExitOK
}
