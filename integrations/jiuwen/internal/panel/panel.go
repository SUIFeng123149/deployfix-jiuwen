// Package panel 是**只读**的协同可视化数据源（N6）。
//
// # 为什么是独立 mux 而不是加进 internal/httpapi
//
// 既有 HTTP 面 59 条路由，每条都钉在 docs/dev/web-api.md 与 docs_routes_test.go 的双向守卫上。
// 协同事件是**评审用的只读视图**，与产品的接口面不是一回事 —— 塞进去等于让那条守卫每天红一次。
//
// # 面版是只读的
//
// 这里**没有任何执行入口**：没有「重跑」「取消」「批准」之类的动作。评审看的是
// 「哪个 Agent 在做什么、为什么交棒」，不是操控台。
package panel

import "fmt"

// Event 是编排层交上来的一次动作（数据源：python/ojw/agents/orchestrator.py 的 Step）。
type Event struct {
	Seq       int
	TS        int64
	Agent     string
	Action    string
	HandoffTo string
	Reason    string
	Scenario  string
}

// Replay 把事件折成**可逐条比对**的文本行（同一输入永远同一输出）。
func Replay(events []Event) []string {
	lines := make([]string, 0, len(events))
	for _, event := range events {
		lines = append(lines, fmt.Sprintf("#%d %s → %s | %s | reason=%s",
			event.Seq, event.Agent, orNone(event.HandoffTo), event.Action, quoteOrEmpty(event.Reason)))
	}
	return lines
}

// AgentSequence 是 Agent 出现的先后顺序（可视化与判据都用它）。
func AgentSequence(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, agentOf(line))
	}
	return out
}

// HasReason 判断一行里是否真的带了理由（空理由不算）。
func HasReason(line string) bool {
	const marker = "reason="
	index := indexOf(line, marker)
	if index < 0 {
		return false
	}
	rest := line[index+len(marker):]
	return rest != "" && rest != "-"
}

func orNone(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func quoteOrEmpty(reason string) string {
	if reason == "" {
		return "-"
	}
	return reason
}

func agentOf(line string) string {
	// 行格式固定为 "#<seq> <agent> → …"，取第二个字段即可（不引入正则，避免跨平台差异）。
	fields := splitFields(line)
	if len(fields) < 2 {
		return ""
	}
	return fields[1]
}
