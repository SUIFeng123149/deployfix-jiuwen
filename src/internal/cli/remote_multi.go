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

func remoteDeployElapsed(elapsed time.Duration) string {
	seconds := elapsed.Seconds()
	return pyStr(int64(seconds*10)/10) + "s"
}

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
