package tools

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/pyjson"
)

func TestProjectDeployScriptRunsInSandboxWhenGateOpen(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := sandboxExecCtx(root)
	runner := &sandboxRunnerStub{result: SandboxResult{Sandboxed: true, ExitCode: 0, Stdout: "ok"}}
	ctx.SandboxRunner = runner
	hostCalls := 0
	deps := t3LegacyDeps(func([]string, string, map[string]string, int, func(string)) (*RunResult, error) {
		hostCalls++
		return &RunResult{Code: 0, Output: "host"}, nil
	}, nil)
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"sh", "deploy.sh"}),
		pyjson.F("justification", "验证项目部署脚本走沙箱")), ctx)
	if runner.calls != 1 || hostCalls != 0 {
		t.Fatalf("deploy.sh routing: sandbox_calls=%d host_calls=%d result=%+v", runner.calls, hostCalls, result)
	}
	if len(ctx.ExecutionRecords) == 0 || ctx.ExecutionRecords[len(ctx.ExecutionRecords)-1].ExecutionPlane != "sandbox" {
		t.Fatalf("execution records=%+v", ctx.ExecutionRecords)
	}
}
