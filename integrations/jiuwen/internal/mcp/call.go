package mcp

import (
	"encoding/json"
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
func AllowedByDefault(name string) bool {
	return !isAgentControlTool(name) && readOnlyTools[name]
}

// CallTool 执行一次工具调用，返回既有的 `tools.ToolResult`（**不改语义**）。
//
// 三层拦截都在调用 `Execute` **之前**，顺序是判据：
//  1. **未知工具**先报（否则空上下文会把「名字打错」误报成「上下文缺失」）；
//  2. 写/执行类工具在闸门关着时直接拒绝（理由里点名闸门）；
//  3. 闸门开着也**不自己执行** —— 转给同一个 `ToolRegistry.Execute`，
//     审批、沙箱、审计、截断、`tool_result` 指纹全部照旧。
func CallTool(reg *tools.ToolRegistry, writeGateOpen bool, ctx *tools.ToolContext, deps tools.Deps, name string,
	args *pyjson.Object) tools.ToolResult {
	return CallToolWithEnv(reg, writeGateOpen, ctx, deps, nil, name, args)
}

type runtimeSandboxRunner struct {
	inner tools.SandboxRunner
	env   func(string) string
}

func (runner runtimeSandboxRunner) RunSandbox(command tools.SandboxCommand,
	onLine func(string)) (tools.SandboxResult, error) {
	return runner.inner.RunSandbox(command, onLine)
}

type envSandboxRunner interface {
	WithEnv(func(string) string) tools.SandboxRunner
}

type overrideSandboxRunner interface {
	WithOverrides(map[string]string) tools.SandboxRunner
}

func CallToolWithEnv(reg *tools.ToolRegistry, writeGateOpen bool, ctx *tools.ToolContext,
	deps tools.Deps, runtimeEnv func(string) string, name string, args *pyjson.Object) tools.ToolResult {
	return callTool(reg, writeGateOpen, ctx, deps, runtimeEnv, name, args, nil)
}

func callTool(reg *tools.ToolRegistry, writeGateOpen bool, ctx *tools.ToolContext,
	deps tools.Deps, runtimeEnv func(string) string, name string, args *pyjson.Object,
	confirm func(tools.ApprovalRequest) bool) tools.ToolResult {
	if ctx != nil {
		ctx.RequestApproval = confirm
		if confirm == nil {
			ctx.RequestApproval = func(tools.ApprovalRequest) bool { return false }
		}
	}
	if reg == nil {
		return tools.ToolResult{OK: false, Output: "工具注册表为空"}
	}
	if isAgentControlTool(name) {
		return tools.ToolResult{OK: false,
			Output: "控制工具 " + name + " 不通过 MCP 暴露或执行：必须由 Agent 状态机与审批链处理"}
	}
	if _, known := reg.Get(name); !known {
		return tools.ToolResult{OK: false, Output: "未知工具: " + name}
	}
	if !AllowedByDefault(name) && !writeGateOpen && !IntrospectionTools(name) {
		return tools.ToolResult{OK: false, Output: "工具 " + name + " 默认不开：MCP 这一层只放行只读工具面。" +
			"要放行写/执行类请显式设 " + WriteGateEnv + "=1（放行后仍受引擎侧审批与沙箱约束）"}
	}
	if ctx == nil {
		return tools.ToolResult{OK: false, Output: "缺少工具上下文（ToolContext 为空）"}
	}
	if runtimeEnv != nil && ctx.SandboxRunner != nil {
		copied := *ctx
		if bridged, ok := ctx.SandboxRunner.(envSandboxRunner); ok {
			copied.SandboxRunner = bridged.WithEnv(runtimeEnv)
		}
		if staged, ok := copied.SandboxRunner.(overrideSandboxRunner); ok {
			environment := stagedApprovalEnv(runtimeEnv)
			if len(environment) > 0 && runtimeEnv("DEPLOYFIX_JIUWEN_PROBE_ONLY") == "" {
				environment["DEPLOYFIX_JIUWEN_STAGED_DEPLOY"] = "1"
			}
			if len(environment) > 0 {
				copied.SandboxRunner = staged.WithOverrides(environment)
			}
		}
		ctx = &copied
	}
	if name == "verify_probe" && readOnlyProbeEnv(runtimeEnv) {
		probeCtx := *ctx
		probeCtx.Config = map[string]any{"approval": map[string]any{
			"tier1": "deny", "tier2": "deny", "tier3": "deny"}}
		probeCtx.RequestApproval = func(tools.ApprovalRequest) bool { return false }
		probeCtx.ApprovedT1 = map[string]bool{}
		probeCtx.ApprovedFamilies = map[string]bool{}
		ctx = &probeCtx
	}
	return reg.Execute(overlaySystemDeps(deps), name, args, ctx)
}

// CallToolConfirmed runs a gated tool only after Confirm accepts its exact
// action. Read-only tools do not invoke the confirmation callback.
func CallToolConfirmed(reg *tools.ToolRegistry, writeGateOpen bool, ctx *tools.ToolContext,
	name string, args *pyjson.Object,
	confirm func(tools.ApprovalRequest) bool,
	_ ...bool) tools.ToolResult {
	return callTool(reg, writeGateOpen, ctx,
		tools.System(tools.SystemOptions{GateEnv: os.Getenv}), nil, name, args, confirm)
}

func stagedApprovalEnv(getenv func(string) string) map[string]string {
	if getenv == nil {
		getenv = os.Getenv
	}
	var receipt struct {
		Schema     string `json:"schema"`
		Version    int    `json:"version"`
		Action     string `json:"action"`
		KeyVersion string `json:"key_version"`
		Proof      string `json:"proof"`
	}
	raw := getenv("DEPLOYFIX_JIUWEN_STAGED_APPROVAL")
	if getenv("DEPLOYFIX_JIUWEN_PROBE_ONLY") != "" ||
		getenv("DEPLOYFIX_N5_PROOF_SESSION_ARM") != "1" ||
		json.Unmarshal([]byte(raw), &receipt) != nil ||
		receipt.Schema != "deployfix-approval-v2" || receipt.Version != 1 ||
		receipt.Action != "deployfix-check deploy" ||
		receipt.KeyVersion != "local-v1" || len(receipt.Proof) != 64 ||
		getenv("DEPLOYFIX_JIUWEN_STAGED_KEY_VERSION") != receipt.KeyVersion ||
		getenv("DEPLOYFIX_JIUWEN_STAGED_RECEIPT_PROOF") != receipt.Proof {
		return nil
	}
	return map[string]string{
		"DEPLOYFIX_JIUWEN_STAGED_APPROVAL":      raw,
		"DEPLOYFIX_JIUWEN_STAGED_KEY_VERSION":   receipt.KeyVersion,
		"DEPLOYFIX_JIUWEN_STAGED_RECEIPT_PROOF": receipt.Proof,
		"DEPLOYFIX_N5_PROOF_SESSION_ARM":        "1",
	}
}

func readOnlyProbeEnv(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	if getenv("DEPLOYFIX_JIUWEN_MCP_APPROVAL") != "" ||
		getenv("DEPLOYFIX_N5_PROOF_SESSION_ARM") != "" ||
		getenv("DEPLOYFIX_N5_PROOF_SESSION") != "" {
		return false
	}
	return strings.TrimSpace(getenv("DEPLOYFIX_JIUWEN_PROBE_ONLY")) == "1"
}

func overlaySystemDeps(overrides tools.Deps) tools.Deps {
	system := tools.System(tools.SystemOptions{GateEnv: os.Getenv})
	if overrides.FS != nil {
		system.FS = overrides.FS
	}
	if overrides.ExpandUser != nil {
		system.ExpandUser = overrides.ExpandUser
	}
	if overrides.Platform != nil {
		system.Platform = overrides.Platform
	}
	if overrides.Runner != nil {
		system.Runner = overrides.Runner
	}
	if overrides.RunText != nil {
		system.RunText = overrides.RunText
	}
	if overrides.BgLauncher != nil {
		system.BgLauncher = overrides.BgLauncher
	}
	if overrides.HTTP != nil {
		system.HTTP = overrides.HTTP
	}
	if overrides.Env != nil {
		system.Env = overrides.Env
	}
	if overrides.Compose != nil {
		system.Compose = overrides.Compose
	}
	if overrides.Toolchain != nil {
		system.Toolchain = overrides.Toolchain
	}
	if overrides.Now != nil {
		system.Now = overrides.Now
	}
	if overrides.UUID != nil {
		system.UUID = overrides.UUID
	}
	if overrides.Events != nil {
		system.Events = overrides.Events
	}
	if overrides.Pids != nil {
		system.Pids = overrides.Pids
	}
	if overrides.GateEnv != nil {
		system.GateEnv = overrides.GateEnv
	}
	if overrides.Verify != nil {
		system.Verify = overrides.Verify
	}
	if overrides.ClusterPlan != nil {
		system.ClusterPlan = overrides.ClusterPlan
	}
	if overrides.ResolveTool != nil {
		system.ResolveTool = overrides.ResolveTool
	}
	if overrides.GetKB != nil {
		system.GetKB = overrides.GetKB
	}
	if overrides.ProjectIssues != nil {
		system.ProjectIssues = overrides.ProjectIssues
	}
	return system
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
