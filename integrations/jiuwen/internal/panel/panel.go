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
	fields := splitFields(line)
	if len(fields) < 2 {
		return ""
	}
	return fields[1]
}
