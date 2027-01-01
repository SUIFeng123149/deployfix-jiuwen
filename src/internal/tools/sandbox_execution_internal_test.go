package tools

import (
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

func snapshotWithEntry() *t3EvidenceSnapshot {
	return &t3EvidenceSnapshot{entries: []any{map[string]any{"kind": "seed"}}, records: [][]string{{"seed"}}}
}

type sandboxRunnerStub struct {
	calls  int
	result SandboxResult
	err    error
}

func (s *sandboxRunnerStub) RunSandbox(command SandboxCommand, onLine func(string)) (SandboxResult, error) {
	s.calls++
	return s.result, s.err
}

func sandboxExecCtx(root string) *ToolContext {
	ctx := NewToolContext(models.ProjectProfile{Root: root, DeployMethod: "local"}, models.NewEnvFingerprint(), root)
	ctx.Config = map[string]any{"approval": map[string]any{"tier2": "auto", "tier3": "danger"}}
	ctx.RequestApproval = func(ApprovalRequest) bool { return true }
	ctx.SandboxGateOpen = true
	ctx.Config["approval"] = map[string]any{"tier2": "auto", "tier3": "user"}
	return ctx
}

func TestT2UsesSandboxWhenGateOpenAndNeverHostFallback(t *testing.T) {
	root := t.TempDir()
	ctx := sandboxExecCtx(root)
	runner := &sandboxRunnerStub{result: SandboxResult{Sandboxed: true, ExitCode: 0, Stdout: "ok"}}
	ctx.SandboxRunner = runner
	hostCalls := 0
	deps := t3LegacyDeps(func([]string, string, map[string]string, int, func(string)) (*RunResult, error) {
		hostCalls++
		return &RunResult{Code: 0}, nil
	}, func([]string, string, map[string]string, string) (int, error) { return 0, nil })
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"sh", "-c", "npm install"}),
		pyjson.F("justification", "sandbox route test")), ctx)
	if !result.OK || runner.calls != 1 || hostCalls != 0 {
		t.Fatalf("sandbox result=%+v calls=%d host=%d", result, runner.calls, hostCalls)
	}
	if len(ctx.ExecutionRecords) != 1 || ctx.ExecutionRecords[0].ExecutionPlane != "sandbox" {
		t.Fatalf("execution records=%+v", ctx.ExecutionRecords)
	}
}

func TestT2GateOpenWithoutRunnerRefusesHost(t *testing.T) {
	root := t.TempDir()
	ctx := sandboxExecCtx(root)
	hostCalls := 0
	deps := t3LegacyDeps(func([]string, string, map[string]string, int, func(string)) (*RunResult, error) {
		hostCalls++
		return &RunResult{Code: 0}, nil
	}, func([]string, string, map[string]string, string) (int, error) { return 0, nil })
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"sh", "-c", "npm install"}),
		pyjson.F("justification", "sandbox refusal test")), ctx)
	if result.OK || hostCalls != 0 || !strings.Contains(result.Output, "沙箱闸门") {
		t.Fatalf("result=%+v host=%d", result, hostCalls)
	}
}

func TestT3NeverRunsInSandboxEvenWhenGateOpen(t *testing.T) {
	root := t.TempDir()
	ctx := sandboxExecCtx(root)
	runner := &sandboxRunnerStub{result: SandboxResult{Sandboxed: true}}
	ctx.SandboxRunner = runner
	ctx.Snapshot = snapshotWithEntry()
	deps := t3LegacyDeps(nil, nil)
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"rm", "-rf", "/"}),
		pyjson.F("justification", "t3 sandbox refusal test")), ctx)
	if result.OK || runner.calls != 0 {
		t.Fatalf("result=%+v sandbox_calls=%d", result, runner.calls)
	}
	if !result.OK && !strings.Contains(result.Output, "永不自动执行") {
		t.Fatalf("unexpected output: %s", result.Output)
	}
}
