package mcp

import (
	"deployfix/src/internal/agent"
	"deployfix/src/internal/tools"
)

// isAgentControlTool reports whether name is an Agent state-machine action.
// These names are model-facing schemas intercepted by internal/agent, not
// business tools that ToolRegistry can safely execute through MCP.
func isAgentControlTool(name string) bool {
	for _, control := range agent.ControlToolNames {
		if name == control {
			return true
		}
	}
	return false
}

// businessToolNames preserves registry order while excluding Agent controls.
func businessToolNames(reg *tools.ToolRegistry) []string {
	if reg == nil {
		return nil
	}
	names := reg.Names()
	out := make([]string, 0, len(names))
	for _, name := range names {
		if !isAgentControlTool(name) {
			out = append(out, name)
		}
	}
	return out
}
