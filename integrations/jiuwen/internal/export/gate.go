package export

import "strings"

type Gates struct {
	MCP     bool // DEPLOYFIX_JIUWEN_MCP：起 stdio MCP Server
	Agents  bool // DEPLOYFIX_JIUWEN_AGENTS：四专职 Agent + WorkflowAgent
	Sandbox bool // DEPLOYFIX_JIUWEN_SANDBOX：T2/T3 经 AgentOS 沙箱
	Memory  bool // DEPLOYFIX_JIUWEN_MEMORY：agent-memory + SQLite 兜底
}

func GatesFrom(getenv func(string) string) Gates {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return Gates{
		MCP:     enabledByDefault(getenv("DEPLOYFIX_JIUWEN_MCP")),
		Agents:  enabledByDefault(getenv("DEPLOYFIX_JIUWEN_AGENTS")),
		Sandbox: truthy(getenv("DEPLOYFIX_JIUWEN_SANDBOX")),
		Memory:  truthy(getenv("DEPLOYFIX_JIUWEN_MEMORY")),
	}
}

func enabledByDefault(raw string) bool {
	raw = lower(strings.TrimSpace(raw))
	switch raw {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

func truthy(raw string) bool {
	switch lower(raw) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func lower(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r >= 65 && r <= 90 {
			r += 32
		}
		out = append(out, r)
	}
	return string(out)
}
