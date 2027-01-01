package tools

import (
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

func TestT2BackgroundWithSandboxGateOpenMustNotStartHostProcess(t *testing.T) {
	root := t.TempDir()
	ctx := sandboxExecCtx(root)
	runner := &sandboxRunnerStub{result: SandboxResult{Sandboxed: true, ExitCode: 0, Stdout: "hosted"}}
	ctx.SandboxRunner = runner
	hostBgCalls := 0
	deps := t3LegacyDeps(nil, nil)
	deps.BgLauncher = func(argv []string, cwd string, env map[string]string, logPath string) (int, error) {
		hostBgCalls++
		return 4242, nil
	}
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"sh", "-c", "nohup python3 -m http.server 18091 &"}),
		pyjson.F("background", true),
		pyjson.F("justification", "background sandbox route test")), ctx)
	if hostBgCalls != 0 {
		t.Fatalf("T2 background bypassed sandbox: host BgLauncher called %d time(s); result=%+v", hostBgCalls, result)
	}
	if runner.calls != 1 {
		t.Fatalf("sandbox runner calls=%d, want 1; result=%+v", runner.calls, result)
	}
}

var _ = models.NewEnvFingerprint
