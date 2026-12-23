// Package export 把工具注册表导出成 MCP 所需的结构，并提供功能开关配置。
package export

// Gates 是 openJiuwen 集成的功能开关。
type Gates struct {
	MCP     bool // DEPLOYFIX_JIUWEN_MCP：起 stdio MCP Server
	Agents  bool // DEPLOYFIX_JIUWEN_AGENTS：四专职 Agent + WorkflowAgent
	Sandbox bool // DEPLOYFIX_JIUWEN_SANDBOX：T2/T3 经 AgentOS 沙箱
	Memory  bool // DEPLOYFIX_JIUWEN_MEMORY：agent-memory + SQLite 兜底
}

// GatesFrom 从环境读取功能开关。多 Agent 未设置时默认启用。
func GatesFrom(getenv func(string) string) Gates {
	if getenv == nil {
		return Gates{Agents: true}
	}
	return Gates{
		MCP:     truthy(getenv("DEPLOYFIX_JIUWEN_MCP")),
		Agents:  enabledByDefault(getenv("DEPLOYFIX_JIUWEN_AGENTS")),
		Sandbox: truthy(getenv("DEPLOYFIX_JIUWEN_SANDBOX")),
		Memory:  truthy(getenv("DEPLOYFIX_JIUWEN_MEMORY")),
	}
}

func enabledByDefault(raw string) bool {
	if lower(raw) == "" {
		return true
	}
	return truthy(raw)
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
