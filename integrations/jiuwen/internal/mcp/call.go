package mcp

import (
	"os"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// readOnlyTools 是**默认放行**的只读工具集。
//
// 为什么要有这份清单：MCP 这一层是新开的一个入口，而妙手既有的执行类工具背后是
// 审批链 + 沙箱 + 审计（`internal/sandbox` / `internal/agent`）。MCP 侧若默认全放行，
// 等于**绕过审批**从另一条路执行命令 —— 那是把安全等级往下调，本任务明确不允许。
// 所以默认只开只读面；写/执行类必须显式设 `DEPLOYFIX_JIUWEN_MCP_WRITE=1`，
// 且**仍然**受引擎那一侧的审批与沙箱约束（本层从不自己执行命令）。
var readOnlyTools = map[string]bool{
	"read_file":          true,
	"list_dir":           true,
	"search":             true,
	"env_info":           true,
	"logs_fetch":         true,
	"kb_search":          true,
	"known_issue_lookup": true,
	"service_events":     true,
}

// WriteGateEnv 是「允许写/执行类工具」的闸门名（与仓库既有闸门命名同族）。
const WriteGateEnv = "DEPLOYFIX_JIUWEN_MCP_WRITE"

// AllowedByDefault 判断一个工具是否在默认放行清单里。
func AllowedByDefault(name string) bool { return readOnlyTools[name] }

// CallTool 执行一次工具调用，返回既有的 `tools.ToolResult`（**不改语义**）。
//
// 三层拦截都在调用 `Execute` **之前**，顺序是判据：
//  1. **未知工具**先报（否则空上下文会把「名字打错」误报成「上下文缺失」）；
//  2. 写/执行类工具在闸门关着时直接拒绝（理由里点名闸门）；
//  3. 闸门开着也**不自己执行** —— 转给同一个 `ToolRegistry.Execute`，
//     审批、沙箱、审计、截断、`tool_result` 指纹全部照旧。
func CallTool(reg *tools.ToolRegistry, writeGateOpen bool, ctx *tools.ToolContext, name string,
	args *pyjson.Object) tools.ToolResult {
	if ctx != nil {
		ctx.RequestApproval = func(tools.ApprovalRequest) bool { return false }
	}
	return executeTool(reg, writeGateOpen || IntrospectionTools(name), ctx, name, args)
}

// CallToolConfirmed runs a gated tool only after Confirm accepts its exact
// action. Read-only tools do not invoke the confirmation callback.
func CallToolConfirmed(reg *tools.ToolRegistry, writeGateOpen bool, ctx *tools.ToolContext,
	name string, args *pyjson.Object,
	confirm func(tools.ApprovalRequest) bool,
	_ ...bool) tools.ToolResult {
	if ctx != nil && confirm != nil {
		ctx.RequestApproval = func(request tools.ApprovalRequest) bool {
			accepted := confirm(request)
			if accepted {
				// One confirmation is one action, not a session-wide family.
				ctx.ApprovedT1 = map[string]bool{}
				ctx.ApprovedFamilies = map[string]bool{}
			}
			return accepted
		}
	}
	return executeTool(reg, writeGateOpen || IntrospectionTools(name), ctx, name, args)
}

func executeTool(reg *tools.ToolRegistry, writeGateOpen bool, ctx *tools.ToolContext,
	name string, args *pyjson.Object) tools.ToolResult {
	if reg == nil {
		return tools.ToolResult{OK: false, Output: "工具注册表为空"}
	}
	spec, known := reg.Get(name)
	if !known {
		return tools.ToolResult{OK: false, Output: "未知工具: " + name}
	}
	_ = spec
	if !AllowedByDefault(name) && !writeGateOpen {
		return tools.ToolResult{OK: false, Output: "工具 " + name + " 默认不开：MCP 这一层只放行只读工具面。" +
			"要放行写/执行类请显式设 " + WriteGateEnv + "=1（放行后仍受引擎侧审批与沙箱约束）"}
	}
	if ctx == nil {
		return tools.ToolResult{OK: false, Output: "缺少工具上下文（ToolContext 为空）"}
	}
	return reg.Execute(tools.System(tools.SystemOptions{GateEnv: os.Getenv}), name, args, ctx)
}

// WriteGateOpen 读闸门环境（生产 = os.Getenv；单测传假件）。
func WriteGateOpen(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(getenv(WriteGateEnv))) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}
