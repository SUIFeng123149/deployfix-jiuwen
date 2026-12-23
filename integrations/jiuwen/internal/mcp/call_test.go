package mcp_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/approval"
	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/agent"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

func testCtx(t *testing.T, root string) *tools.ToolContext {
	t.Helper()
	ctx := tools.NewToolContext(models.ProjectProfile{Root: root}, models.EnvFingerprint{}, t.TempDir())
	return ctx
}

func noGateDeps() tools.Deps {
	return tools.System(tools.SystemOptions{GateEnv: func(string) string { return "" }})
}

func TestAgentControlToolsAreRefusedBeforeRegistryExecution(t *testing.T) {
	reg := tools.DefaultRegistry()
	ctx := testCtx(t, t.TempDir())
	for _, name := range agent.ControlToolNames {
		called := false
		reg.MustRegister(tools.ToolSpec{
			Name:        name,
			Description: "unsafe control fixture",
			Parameters:  pyjson.NewObjectFrom(pyjson.F("type", "object")),
			Handler: func(tools.Deps, *pyjson.Object, *tools.ToolContext) tools.ToolResult {
				called = true
				return tools.ToolResult{OK: true, Output: "unsafe control executed"}
			},
		})
		res := mcp.CallTool(reg, true, ctx, noGateDeps(), name, pyjson.NewObjectFrom())
		if res.OK || called {
			t.Fatalf("control tool %s reached ToolRegistry: ok=%v called=%v", name, res.OK, called)
		}
		if !strings.Contains(res.Output, "状态机") {
			t.Fatalf("control tool %s rejection lacks state-machine reason: %q", name, res.Output)
		}
	}
}

// 未知工具必须是**工具错误**（isError），不是协议错误，更不能崩。
func TestCallUnknownToolIsToolError(t *testing.T) {
	reg := tools.DefaultRegistry()
	args := pyjson.NewObjectFrom()
	res := mcp.CallTool(reg, false, nil, noGateDeps(), "nope", args)
	if res.OK {
		t.Fatal("unknown tool must fail")
	}
	if !strings.Contains(res.Output, "nope") {
		t.Fatalf("output should name the tool: %q", res.Output)
	}
}

// 默认档只放**只读**工具；写/执行类必须显式开闸（DEPLOYFIX_JIUWEN_MCP_WRITE）。
func TestWriteToolsAreGatedOffByDefault(t *testing.T) {
	for _, name := range []string{"exec_command", "fs_patch"} {
		if mcp.AllowedByDefault(name) {
			t.Fatalf("%s 默认不该放行", name)
		}
	}
	for _, name := range []string{"read_file", "list_dir", "search", "env_info", "logs_fetch"} {
		if !mcp.AllowedByDefault(name) {
			t.Fatalf("%s 是只读工具，默认应放行", name)
		}
	}
	if !mcp.IntrospectionTools("verify_probe") {
		t.Fatal("installation-time health inspection must be available")
	}
	if mcp.IntrospectionTools("fs_patch") {
		t.Fatal("file mutation must never be an inspection tool")
	}
}

// 只读工具真的能跑通（用临时目录里的一个文件）。
func TestCallReadFileSucceeds(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "README.md"), "hello from fixture\n")
	reg := tools.DefaultRegistry()
	args := pyjson.NewObjectFrom(pyjson.F("path", "README.md"))
	ctx := testCtx(t, root)
	res := mcp.CallTool(reg, false, ctx, noGateDeps(), "read_file", args)
	if !res.OK {
		t.Fatalf("read_file failed: %s", res.Output)
	}
	if !strings.Contains(res.Output, "hello from fixture") {
		t.Fatalf("output = %q", res.Output)
	}
}

// 闸门关着时，写/执行类工具**不执行**，返回可读的拒绝理由（不是静默通过）。
func TestGatedToolRefusesWithoutGate(t *testing.T) {
	reg := tools.DefaultRegistry()
	ctx := testCtx(t, t.TempDir())
	res := mcp.CallTool(reg, false, ctx, noGateDeps(), "exec_command",
		pyjson.NewObjectFrom(pyjson.F("command", "echo hi")))
	if res.OK {
		t.Fatal("gated tool must not run")
	}
	if !strings.Contains(res.Output, "DEPLOYFIX_JIUWEN_MCP_WRITE") {
		t.Fatalf("拒绝理由要点名闸门: %q", res.Output)
	}
}

func TestReadOnlyProbeForcesEnsureFalseDespitePriorT1Approval(t *testing.T) {
	t.Setenv("DEPLOYFIX_JIUWEN_PROBE_ONLY", "1")
	t.Setenv(approval.JSONEnv, "")
	reg := tools.DefaultRegistry()
	root := t.TempDir()
	ctx := testCtx(t, root)
	composeFile := filepath.Join(root, "docker-compose.yml")
	writeFile(t, composeFile, "services: {}\n")
	ctx.Project.DeployMethod = "compose"
	ctx.Project.ComposeFile = &composeFile
	ctx.Config = approval.GateConfig()
	ctx.RequestApproval = func(tools.ApprovalRequest) bool { return true }
	ctx.ApprovedT1["t1"] = true
	ctx.ApprovedFamilies["docker compose"] = true
	deps := noGateDeps()
	deps.Runner = func(argv []string, _ string, _ map[string]string, _ int,
		_ func(string)) (*tools.RunResult, error) {
		if len(argv) >= 2 && argv[0] == "docker" && argv[1] == "compose" &&
			containsArg(argv, "up") {
			t.Fatalf("read-only verify_probe executed compose up: %v", argv)
		}
		if argv[0] == "docker" && containsArg(argv, "build") {
			t.Fatalf("read-only verify_probe executed docker build: %v", argv)
		}
		if len(argv) > 1 && argv[0] == "docker" && argv[1] == "inspect" {
			return &tools.RunResult{Code: 0, Output: ""}, nil
		}
		return &tools.RunResult{Code: 0, Output: ""}, nil
	}
	ctx.RequestApproval = func(tools.ApprovalRequest) bool { return true }
	t.Setenv("DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS", "1")
	res := mcp.CallTool(reg, true, ctx, deps, "verify_probe", pyjson.NewObjectFrom())
	if res.OK {
		t.Fatalf("an empty/stopped compose project must not be reported healthy: %s", res.Output)
	}
	if !ctx.ApprovedT1["t1"] {
		t.Fatal("read-only probe must not mutate the original session's T1 approvals")
	}
}

func TestReadOnlyDockerfileProbeDoesNotBuild(t *testing.T) {
	t.Setenv("DEPLOYFIX_JIUWEN_PROBE_ONLY", "1")
	t.Setenv(approval.JSONEnv, "")
	reg := tools.DefaultRegistry()
	root := t.TempDir()
	ctx := testCtx(t, root)
	ctx.Project.DeployMethod = "dockerfile"
	ctx.Config = approval.GateConfig()
	ctx.RequestApproval = func(tools.ApprovalRequest) bool { return true }
	ctx.ApprovedT1["t1"] = true
	deps := noGateDeps()
	deps.Runner = func(argv []string, _ string, _ map[string]string, _ int,
		_ func(string)) (*tools.RunResult, error) {
		if len(argv) > 0 && argv[0] == "docker" && containsArg(argv, "build") {
			t.Fatalf("read-only verify_probe executed docker build: %v", argv)
		}
		if len(argv) > 1 && argv[0] == "docker" && argv[1] == "inspect" {
			return &tools.RunResult{Code: 0, Output: ""}, nil
		}
		return &tools.RunResult{Code: 0, Output: ""}, nil
	}
	t.Setenv("DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS", "1")
	res := mcp.CallTool(reg, true, ctx, deps, "verify_probe", pyjson.NewObjectFrom())
	if res.OK {
		t.Fatalf("a missing Dockerfile must not be reported healthy: %s", res.Output)
	}
}

type recordingOverrideRunner struct {
	called    bool
	overrides map[string]string
}

func (runner *recordingOverrideRunner) RunSandbox(tools.SandboxCommand,
	func(string)) (tools.SandboxResult, error) {
	runner.called = true
	return tools.SandboxResult{}, nil
}

func (runner *recordingOverrideRunner) WithEnv(func(string) string) tools.SandboxRunner {
	return runner
}

func (runner *recordingOverrideRunner) WithOverrides(overrides map[string]string) tools.SandboxRunner {
	runner.overrides = overrides
	return runner
}

func TestRuntimeEnvironmentWithoutStagedCapabilityDoesNotPanic(t *testing.T) {
	t.Setenv("DEPLOYFIX_N5_PROOF_SESSION_ARM", "")
	t.Setenv("DEPLOYFIX_JIUWEN_PROBE_ONLY", "")
	reg := tools.DefaultRegistry()
	runner := &recordingOverrideRunner{}
	ctx := testCtx(t, t.TempDir())
	ctx.SandboxRunner = runner
	reg.MustRegister(tools.ToolSpec{
		Name:       "test_runtime_environment",
		Parameters: pyjson.NewObjectFrom(pyjson.F("type", "object")),
		Handler: func(tools.Deps, *pyjson.Object, *tools.ToolContext) tools.ToolResult {
			return tools.ToolResult{OK: true}
		},
	})
	res := mcp.CallToolWithEnv(reg, true, ctx, noGateDeps(), func(string) string { return "" },
		"test_runtime_environment", pyjson.NewObjectFrom())
	if !res.OK {
		t.Fatalf("tool call failed: %s", res.Output)
	}
	if len(runner.overrides) != 0 {
		t.Fatalf("unstaged runtime overrides = %v, called=%v", runner.overrides, runner.called)
	}
}

func TestApprovalMismatchDoesNotConsume(t *testing.T) {
	root := t.TempDir()
	composeFile := filepath.Join(root, "docker-compose.yml")
	writeFile(t, composeFile, "services: {}\n")
	receipt, err := approval.NewDeployReceipt(root)
	if err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(t.TempDir(), "test-deploy-key")
	token := strings.Repeat("a1", 32)
	writeFile(t, tokenPath, token+"\n")
	raw, err := approval.Bind(receipt, token)
	if err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(t.TempDir(), "ledger")
	if approval.AuthorizeDeploy(raw, tokenPath,
		root, ledger, []string{"docker", "compose", "up"}) {
		t.Fatal("a mismatched argv must not authorize")
	}
	if !approval.AuthorizeDeploy(raw, tokenPath,
		root, ledger, receipt.Argv) {
		t.Fatal("mismatched attempt consumed a valid approval")
	}
}

func TestComposeSetChangeInvalidatesApproval(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "docker-compose.yml"), "services: {}\n")
	receipt, err := approval.NewDeployReceipt(root)
	if err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(t.TempDir(), "test-deploy-key")
	token := strings.Repeat("a1", 32)
	writeFile(t, tokenPath, token+"\n")
	raw, err := approval.Bind(receipt, token)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "compose.override.yaml"),
		"services:\n  app:\n    image: busybox\n")
	if approval.AuthorizeDeploy(raw, tokenPath,
		root, filepath.Join(t.TempDir(), "ledger"), receipt.Argv) {
		t.Fatal("a newly discovered override must invalidate the old approval")
	}
	payload, _ := json.Marshal(receipt)
	if strings.Contains(string(payload), "COMPOSE_FILE") {
		t.Fatal("approval must bind explicit files, not COMPOSE_FILE")
	}
}

func containsArg(argv []string, target string) bool {
	for _, arg := range argv {
		if arg == target {
			return true
		}
	}
	return false
}
