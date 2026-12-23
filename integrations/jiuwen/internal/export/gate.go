// Package export 是**只读快照层**：把既有工具注册表导出成 MCP 需要的形状，
// 并把四个降级开关收成一份可测试的纯函数。
package export

// Gates 是四个降级开关。**默认全关** —— 关着的时候产品行为与分叉前逐字节一致。
type Gates struct {
	MCP     bool // DEPLOYFIX_JIUWEN_MCP：起 stdio MCP Server
	Agents  bool // DEPLOYFIX_JIUWEN_AGENTS：四专职 Agent + WorkflowAgent
	Sandbox bool // DEPLOYFIX_JIUWEN_SANDBOX：T2/T3 经 AgentOS 沙箱
	Memory  bool // DEPLOYFIX_JIUWEN_MEMORY：agent-memory + SQLite 兜底
}

// GatesFrom 从环境读四个开关。
//
// 判据：只认 "1" / "true" / "yes"（大小写不敏感）为开；其余一律关 —— **不猜**。
// 写成 "0" / "off" / 空 / 未设 都当关，与「没配就是关」同义。
func GatesFrom(getenv func(string) string) Gates {
	if getenv == nil {
		return Gates{}
	}
	return Gates{
		MCP:     truthy(getenv("DEPLOYFIX_JIUWEN_MCP")),
		Agents:  truthy(getenv("DEPLOYFIX_JIUWEN_AGENTS")),
		Sandbox: truthy(getenv("DEPLOYFIX_JIUWEN_SANDBOX")),
		Memory:  truthy(getenv("DEPLOYFIX_JIUWEN_MEMORY")),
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
