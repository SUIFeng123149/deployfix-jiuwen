package tools

import (
	"testing"

	"deployfix/src/internal/pyjson"
)

func TestDockerCommandUsesHostDockerPlaneNotSandbox(t *testing.T) {
	root := t.TempDir()
	ctx := sandboxExecCtx(root)
	runner := &sandboxRunnerStub{result: SandboxResult{Sandboxed: true, ExitCode: 0}}
	ctx.SandboxRunner = runner
	hostCalls := 0
	ctx.DockerCommandRunner = func(argv []string, cwd string, env map[string]string, timeout int,
		onLine func(string)) (*RunResult, error) {
		hostCalls++
		return &RunResult{Code: 0, Output: "docker ok"}, nil
	}
	deps := t3LegacyDeps(nil, nil)
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"docker", "compose", "up", "-d"}),
		pyjson.F("justification", "docker must use the host daemon")), ctx)
	if !result.OK || runner.calls != 0 || hostCalls != 1 {
		t.Fatalf("result=%+v sandbox_calls=%d host_docker_calls=%d", result, runner.calls, hostCalls)
	}
	if len(ctx.ExecutionRecords) != 1 || ctx.ExecutionRecords[0].ExecutionPlane != "host-docker" {
		t.Fatalf("execution records=%+v", ctx.ExecutionRecords)
	}
}

func TestDockerBackgroundUsesHostDockerPlane(t *testing.T) {
	root := t.TempDir()
	ctx := sandboxExecCtx(root)
	runner := &sandboxRunnerStub{result: SandboxResult{Sandboxed: true, ExitCode: 0}}
	ctx.SandboxRunner = runner
	hostCalls := 0
	ctx.DockerBackgroundLauncher = func(argv []string, cwd string, env map[string]string, logPath string) (int, error) {
		hostCalls++
		return 4242, nil
	}
	deps := t3LegacyDeps(nil, nil)
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"docker-compose", "up", "-d"}),
		pyjson.F("background", true),
		pyjson.F("justification", "docker background must use the host daemon")), ctx)
	if !result.OK || runner.calls != 0 || hostCalls != 1 {
		t.Fatalf("result=%+v sandbox_calls=%d host_docker_calls=%d", result, runner.calls, hostCalls)
	}
	if len(ctx.ExecutionRecords) != 1 || ctx.ExecutionRecords[0].ExecutionPlane != "host-docker" {
		t.Fatalf("execution records=%+v", ctx.ExecutionRecords)
	}
}

func TestNonDockerT0UsesSandboxWhenGateOpen(t *testing.T) {
	root := t.TempDir()
	ctx := sandboxExecCtx(root)
	runner := &sandboxRunnerStub{result: SandboxResult{Sandboxed: true, ExitCode: 0, Stdout: "ok"}}
	ctx.SandboxRunner = runner
	hostCalls := 0
	deps := t3LegacyDeps(func([]string, string, map[string]string, int, func(string)) (*RunResult, error) {
		hostCalls++
		return &RunResult{Code: 0}, nil
	}, nil)
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"python3", "--version"}),
		pyjson.F("justification", "T0 must stay in the sandbox")), ctx)
	if !result.OK || runner.calls != 1 || hostCalls != 0 {
		t.Fatalf("result=%+v sandbox_calls=%d host_calls=%d", result, runner.calls, hostCalls)
	}
}
