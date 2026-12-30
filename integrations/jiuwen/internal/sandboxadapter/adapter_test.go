package sandboxadapter_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"deployfix/src/integrations/jiuwen/internal/sandboxadapter"
	"deployfix/src/internal/tools"
)

func bridgeTestEnvironment(values map[string]string) func(string) string {
	return func(key string) string {
		if value, ok := values[key]; ok {
			return value
		}
		if key == "PATH" || key == "SYSTEMROOT" || key == "WINDIR" ||
			key == "COMSPEC" || key == "PATHEXT" || key == "TEMP" ||
			key == "TMP" || key == "TMPDIR" || key == "USERPROFILE" ||
			key == "HOME" {
			return os.Getenv(key)
		}
		return ""
	}
}

func bridgeTestPython(t *testing.T) string {
	t.Helper()
	var candidates []string
	if explicit := strings.TrimSpace(os.Getenv("DEPLOYFIX_JIUWEN_SANDBOX_PYTHON")); explicit != "" {
		candidates = append(candidates, explicit)
	}
	for _, root := range []string{filepath.Join("..", "..", "python"), "python"} {
		for _, venv := range []string{".venv-ojw", ".venv"} {
			candidates = append(candidates,
				filepath.Join(root, venv, "Scripts", "python.exe"),
				filepath.Join(root, venv, "bin", "python"))
		}
	}
	for _, candidate := range candidates {
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if info, err := os.Stat(absolute); err == nil && !info.IsDir() {
			return absolute
		}
	}
	t.Skip("checked-in .venv-ojw interpreter unavailable")
	return ""
}

func TestNoopNeverClaimsSandboxed(t *testing.T) {
	result, err := (sandboxadapter.Noop{}).Run(
		context.Background(), sandboxadapter.Command{Argv: []string{"true"}, Tier: 2})
	if err == nil || result.Sandboxed {
		t.Fatalf("unwired no-op result=%+v err=%v", result, err)
	}
}

func TestDangerousCommandIsRefusedEvenWithSandbox(t *testing.T) {
	sinkCalled := false
	result, err := (sandboxadapter.Jiuwen{
		RunInSandbox: func(context.Context, sandboxadapter.Command) (sandboxadapter.Result, error) {
			sinkCalled = true
			return sandboxadapter.Result{ExitCode: 0, Sandboxed: true}, nil
		},
	}).Run(context.Background(), sandboxadapter.Command{
		Argv: []string{"rm", "-rf", "/"}, Tier: 3,
	})
	if !errors.Is(err, sandboxadapter.ErrTier3NeverAuto) || sinkCalled || result.Sandboxed {
		t.Fatalf("dangerous command escaped refusal: result=%+v called=%v err=%v",
			result, sinkCalled, err)
	}
}

func TestUnavailableSandboxRefusesInsteadOfFallingBack(t *testing.T) {
	hostCalled := false
	_, err := (sandboxadapter.Jiuwen{
		RunInProcess: func(context.Context, sandboxadapter.Command) (sandboxadapter.Result, error) {
			hostCalled = true
			return sandboxadapter.Result{ExitCode: 0}, nil
		},
	}).Run(context.Background(), sandboxadapter.Command{
		Argv: []string{"apt-get", "--version"}, Tier: 2,
	})
	if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) || hostCalled {
		t.Fatalf("unavailable sink fell back to host: called=%v err=%v", hostCalled, err)
	}
}

func TestTier2GoesToSandboxAndReportsIt(t *testing.T) {
	sandboxCalled, hostCalled := false, false
	result, err := (sandboxadapter.Jiuwen{
		RunInProcess: func(context.Context, sandboxadapter.Command) (sandboxadapter.Result, error) {
			hostCalled = true
			return sandboxadapter.Result{ExitCode: 0}, nil
		},
		RunInSandbox: func(_ context.Context, command sandboxadapter.Command) (sandboxadapter.Result, error) {
			sandboxCalled = true
			if command.Tier != 2 {
				t.Fatalf("sandbox tier = %d, want 2", command.Tier)
			}
			return sandboxadapter.Result{ExitCode: 0, Stdout: "sandbox-ok", Sandboxed: true}, nil
		},
	}).Run(context.Background(), sandboxadapter.Command{
		Argv: []string{"apt-get", "--version"}, Tier: 2,
	})
	if err != nil || !sandboxCalled || hostCalled || !result.Sandboxed {
		t.Fatalf("tier2 routing result=%+v sandbox=%v host=%v err=%v",
			result, sandboxCalled, hostCalled, err)
	}
}

func TestLowTierStaysInProcess(t *testing.T) {
	sandboxCalled, hostCalled := false, false
	result, err := (sandboxadapter.Jiuwen{
		RunInProcess: func(context.Context, sandboxadapter.Command) (sandboxadapter.Result, error) {
			hostCalled = true
			return sandboxadapter.Result{ExitCode: 0, Stdout: "host", Sandboxed: true}, nil
		},
		RunInSandbox: func(context.Context, sandboxadapter.Command) (sandboxadapter.Result, error) {
			sandboxCalled = true
			return sandboxadapter.Result{Sandboxed: true}, nil
		},
	}).Run(context.Background(), sandboxadapter.Command{
		Argv: []string{"pwd"}, Tier: 1,
	})
	if err != nil || sandboxCalled || !hostCalled || result.Sandboxed {
		t.Fatalf("low-tier routing result=%+v sandbox=%v host=%v err=%v",
			result, sandboxCalled, hostCalled, err)
	}
}

func TestBridgeMissingPythonIsUnavailable(t *testing.T) {
	runner := &sandboxadapter.BridgeRunner{
		Python: filepath.Join(t.TempDir(), "missing-python"),
		Env:    bridgeTestEnvironment(nil),
	}
	_, err := runner.RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: t.TempDir(), TimeoutSeconds: 1,
	}, nil)
	if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) {
		t.Fatalf("missing interpreter must fail closed, got %v", err)
	}
}

func TestBridgeForwardsWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	python := bridgeTestPython(t)
	moduleDir := filepath.Join(root, "ojw")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := `import json
import os
import sys

json.load(sys.stdin)
print("DEPLOYFIX_SANDBOX_RESULT=" + json.dumps({
    "ok": True,
    "exit_code": 0,
    "stdout": os.getcwd(),
    "stderr": "",
    "sandboxed": True,
}))
`
	if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	workdir := t.TempDir()
	runner := &sandboxadapter.BridgeRunner{Python: python, Env: bridgeTestEnvironment(map[string]string{
		"DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH": root,
	})}
	result, err := runner.RunSandbox(tools.SandboxCommand{
		Argv: []string{"pwd"}, Tier: 2, Dir: workdir, TimeoutSeconds: 1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(result.Stdout) != filepath.Clean(workdir) {
		t.Fatalf("bridge cwd = %q, want %q", result.Stdout, workdir)
	}
}

func TestBridgeParsesFramedResponseAfterNoisyStdout(t *testing.T) {
	root := t.TempDir()
	python := bridgeTestPython(t)
	moduleDir := filepath.Join(root, "ojw")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := `import json
import sys

json.load(sys.stdin)
print("openJiuwen startup line 1")
print("openJiuwen startup line 2")
print("DEPLOYFIX_SANDBOX_RESULT=" + json.dumps({
    "ok": True,
    "exit_code": 0,
    "stdout": "framed-ok",
    "stderr": "",
    "sandboxed": True,
}))
`
	if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &sandboxadapter.BridgeRunner{Python: python, Env: bridgeTestEnvironment(map[string]string{
		"DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH": root,
	})}
	result, err := runner.RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: t.TempDir(), TimeoutSeconds: 2,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Stdout != "framed-ok" || !result.Sandboxed {
		t.Fatalf("framed result = %+v", result)
	}
}

func TestBridgeRejectsMalformedAndMissingResultFrames(t *testing.T) {
	python := bridgeTestPython(t)
	tests := []struct {
		name   string
		source string
	}{
		{
			name: "malformed",
			source: `import sys
sys.stdin.read()
print("DEPLOYFIX_SANDBOX_RESULT=not-json")
`,
		},
		{
			name: "missing",
			source: `import sys
sys.stdin.read()
print("openJiuwen log without a result frame")
`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			moduleDir := filepath.Join(root, "ojw")
			if err := os.MkdirAll(moduleDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"),
				[]byte(test.source), 0o644); err != nil {
				t.Fatal(err)
			}
			env := map[string]string{
				"DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH": root,
			}
			runner := &sandboxadapter.BridgeRunner{Python: python, Env: bridgeTestEnvironment(env)}
			_, err := runner.RunSandbox(tools.SandboxCommand{
				Argv: []string{"true"}, Tier: 2, Dir: t.TempDir(), TimeoutSeconds: 2,
			}, nil)
			if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) {
				t.Fatalf("%s frame must fail closed, got %v", test.name, err)
			}
		})
	}
}

func TestBridgeTimeoutKillsStalledPython(t *testing.T) {
	root := t.TempDir()
	python := bridgeTestPython(t)
	moduleDir := filepath.Join(root, "ojw")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "stall-started")
	source := `import os
import sys
import time

with open(os.environ["N3_STALL_MARKER"], "w", encoding="utf-8") as out:
    out.write(str(os.getpid()))
while sys.stdin.readline():
    time.sleep(0.1)
time.sleep(30)
`
	if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH": root,
		"N3_STALL_MARKER":                     marker,
	}
	runner := &sandboxadapter.BridgeRunner{Python: python, Env: bridgeTestEnvironment(env)}
	start := time.Now()
	_, err := runner.RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: t.TempDir(), TimeoutSeconds: 2,
	}, nil)
	elapsed := time.Since(start)
	if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("want timeout refusal, got %v after %s", err, elapsed)
	}
	if elapsed > 2225*time.Millisecond {
		t.Fatalf("bridge timeout took %s", elapsed)
	}
	payload, statErr := os.ReadFile(marker)
	if statErr != nil {
		t.Fatalf("stalled Python child did not start: %v", statErr)
	}
	pid, parseErr := strconv.Atoi(strings.TrimSpace(string(payload)))
	if parseErr != nil {
		t.Fatalf("parse stalled child pid: %v", parseErr)
	}
	if processAlive(pid) {
		t.Fatalf("stalled Python child %d is still alive", pid)
	}
}

func TestBridgeUsesFullRequestedTimeoutForNearLimitSuccess(t *testing.T) {
	root := t.TempDir()
	python := bridgeTestPython(t)
	moduleDir := filepath.Join(root, "ojw")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := `import json
import sys
import time

json.load(sys.stdin)
time.sleep(0.15)
print("DEPLOYFIX_SANDBOX_RESULT=" + json.dumps({
    "ok": True,
    "exit_code": 0,
    "stdout": "near-limit-ok",
    "stderr": "",
    "sandboxed": True,
}))
`
	if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &sandboxadapter.BridgeRunner{Python: python, Env: bridgeTestEnvironment(map[string]string{
		"DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH": root,
	})}
	start := time.Now()
	result, err := runner.RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: t.TempDir(), TimeoutSeconds: 1,
	}, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("near-limit success was cut off after %s: %v", elapsed, err)
	}
	if elapsed > 1000*time.Millisecond {
		t.Fatalf("near-limit success exceeded requested timeout: %s", elapsed)
	}
	if result.Stdout != "near-limit-ok" || !result.Sandboxed {
		t.Fatalf("near-limit result = %+v", result)
	}
	t.Logf("near_limit_elapsed=%s", elapsed)
}

func TestBridgeRequestedTimeoutDoesNotStartDuringTeardown(t *testing.T) {
	root := t.TempDir()
	python := bridgeTestPython(t)
	moduleDir := filepath.Join(root, "ojw")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"), []byte(`import sys
import time

sys.stdin.read()
time.sleep(2)
`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := (&sandboxadapter.BridgeRunner{
		Python: python,
		Env: bridgeTestEnvironment(map[string]string{
			"DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH": root,
		}),
	}).RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: t.TempDir(), TimeoutSeconds: 1,
	}, nil)
	if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) ||
		!strings.Contains(err.Error(), "timeout") {
		t.Fatalf("run past deadline must time out, got %v", err)
	}
	t.Log("requested_timeout_teardown=PASS")
}

func TestBridgeNearLimitFailure(t *testing.T) {
	root := t.TempDir()
	python := bridgeTestPython(t)
	moduleDir := filepath.Join(root, "ojw")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"), []byte(`import json
import sys

json.load(sys.stdin)
print("DEPLOYFIX_SANDBOX_RESULT=" + json.dumps({
    "ok": False,
    "reason": "near-limit-failure",
    "sandboxed": False,
}))
`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := (&sandboxadapter.BridgeRunner{
		Python: python,
		Env: bridgeTestEnvironment(map[string]string{
			"DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH": root,
		}),
	}).RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: t.TempDir(), TimeoutSeconds: 1,
	}, nil)
	if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) ||
		!strings.Contains(err.Error(), "near-limit-failure") {
		t.Fatalf("near-limit failure must be parsed, got %v", err)
	}
	t.Log("near_limit_failure=PASS")
}

func TestBridgeStartupFailureDoesNotLeaveCaptureFiles(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows capture-file cleanup regression")
	}
	python := bridgeTestPython(t)
	fakePython := python + "-missing-capture-wrapper"
	binDir := filepath.Dir(fakePython)
	before, err := filepath.Glob(filepath.Join(binDir, ".deployfix-sandbox-stdout-*"))
	if err != nil {
		t.Fatal(err)
	}
	known := make(map[string]bool, len(before))
	for _, path := range before {
		known[path] = true
	}
	_, err = (&sandboxadapter.BridgeRunner{Python: fakePython}).RunSandbox(
		tools.SandboxCommand{Argv: []string{"true"}, Tier: 2,
			Dir: t.TempDir(), TimeoutSeconds: 1}, nil)
	if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) {
		t.Fatalf("missing interpreter must fail closed, got %v", err)
	}
	after, err := filepath.Glob(filepath.Join(binDir, ".deployfix-sandbox-stdout-*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range after {
		if !known[path] {
			t.Fatalf("startup failure left capture file %q", filepath.Base(path))
		}
	}
	t.Log("startup_failure_capture_cleanup=PASS")
}

func TestBridgeTimeoutBoundsStartupHang(t *testing.T) {
	root, err := os.MkdirTemp("", "deployfix-startup-hang-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	marker := filepath.Join(root, "startup")
	packageDir := filepath.Join(root, "stallfixture")
	script := buildStalledPythonFixture(t, packageDir)
	runner := &sandboxadapter.BridgeRunner{
		Python: script,
		Env: bridgeTestEnvironment(map[string]string{
			"N3_STARTUP_MARKER": marker,
		}),
	}
	start := time.Now()
	_, err = runner.RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: root, TimeoutSeconds: 1,
	}, nil)
	elapsed := time.Since(start)
	if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) ||
		!strings.Contains(err.Error(), "timeout") {
		t.Fatalf("startup hang must time out, got %v after %s", err, elapsed)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("startup timeout exceeded request budget: %s", elapsed)
	}
	for _, suffix := range []string{".started", ""} {
		data, _ := os.ReadFile(marker + suffix)
		if len(data) == 0 {
			continue
		}
		pid, _ := strconv.Atoi(strings.Split(string(data), ",")[0])
		waitForProcessExit(t, pid)
		if processAlive(pid) {
			t.Fatalf("startup-hang process %d survived its job teardown", pid)
		}
	}
	for attempt := 0; attempt < 20; attempt++ {
		if err := os.RemoveAll(root); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	seenPIDs := map[int]bool{}
	for _, suffix := range []string{".started", ""} {
		data, _ := os.ReadFile(marker + suffix)
		for _, raw := range strings.Split(string(data), ",") {
			if pid, _ := strconv.Atoi(strings.TrimSpace(raw)); pid != 0 {
				seenPIDs[pid] = true
			}
		}
	}
	for pid := range seenPIDs {
		waitForProcessExit(t, pid)
		if processAlive(pid) {
			t.Fatalf("startup-hang process %d survived teardown", pid)
		}
	}
	leftovers, _ := filepath.Glob(filepath.Join(root, "python-started*"))
	if len(leftovers) != 0 {
		t.Fatalf("startup fixture unexpectedly wrote a result marker: %v", leftovers)
	}
	for attempt := 0; attempt < 40; attempt++ {
		if err := os.RemoveAll(root); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestBridgeRequestedTimeoutBoundsStartupDelay(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows delayed-startup regression")
	}
	root := t.TempDir()
	python := bridgeTestPython(t)
	marker := filepath.Join(root, "startup-delay-started")
	moduleDir := filepath.Join(root, "ojw")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := `import os
import sys
import time

sys.stdin.read()
with open(os.environ["N3_DELAY_MARKER"], "w", encoding="utf-8") as handle:
    handle.write(str(os.getpid()))
time.sleep(30)
`
	if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"),
		[]byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := (&sandboxadapter.BridgeRunner{
		Python: python,
		Env: bridgeTestEnvironment(map[string]string{
			"DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH": root,
			"N3_DELAY_MARKER":                     marker,
		}),
	}).RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: root, TimeoutSeconds: 1,
	}, nil)
	elapsed := time.Since(start)
	if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) ||
		!strings.Contains(err.Error(), "timeout") {
		t.Fatalf("delayed startup must time out, got %v after %s", err, elapsed)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("request timeout did not cover process startup: %s", elapsed)
	}
	payload, readErr := os.ReadFile(marker)
	if readErr != nil {
		t.Fatalf("delayed Python did not record its PID: %v", readErr)
	}
	pid, parseErr := strconv.Atoi(strings.TrimSpace(string(payload)))
	if parseErr != nil || pid == 0 {
		t.Fatalf("invalid delayed Python PID %q: %v", payload, parseErr)
	}
	waitForProcessExit(t, pid)
	if processAlive(pid) {
		t.Fatalf("delayed Python %d survived timeout", pid)
	}
	t.Logf("startup_delay_elapsed=%s", elapsed)
}

func TestBridgeStalledProcessTreeIsTerminated(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows process-tree regression")
	}
	root := t.TempDir()
	marker := filepath.Join(root, "dir")
	packageDir := filepath.Join(root, "treefixture")
	script := buildStalledPythonFixture(t, packageDir)
	runner := &sandboxadapter.BridgeRunner{
		Python: script,
		Env: bridgeTestEnvironment(map[string]string{
			"N3_DIR_MARKER": marker,
		}),
	}
	started := time.Now()
	_, err := runner.RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: root, TimeoutSeconds: 2,
	}, nil)
	elapsed := time.Since(started)
	if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) ||
		!strings.Contains(err.Error(), "timeout") {
		t.Fatalf("process-tree hang must time out, got %v", err)
	}
	if elapsed > 2500*time.Millisecond {
		t.Fatalf("process-tree timeout exceeded request budget: %s", elapsed)
	}
	payload, readErr := os.ReadFile(marker)
	if readErr != nil {
		t.Fatalf("fixture descendants did not start: %v", readErr)
	}
	recorded := strings.Split(string(payload), ",")
	t.Logf("recorded_process_tree=%s", strings.Join(recorded, ","))
	for _, raw := range recorded {
		pid, parseErr := strconv.Atoi(strings.TrimSpace(raw))
		if parseErr != nil {
			t.Fatalf("parse descendant pid %q: %v", raw, parseErr)
		}
		waitForProcessExit(t, pid)
		if processAlive(pid) {
			t.Fatalf("descendant process %d survived timeout teardown", pid)
		}
	}
	if markerData, _ := os.ReadFile(marker + ".started"); len(markerData) > 0 {
		pid, _ := strconv.Atoi(string(markerData))
		t.Logf("fixture_root_pid=%d", pid)
		waitForProcessExit(t, pid)
		if processAlive(pid) {
			t.Fatalf("fixture interpreter process %d survived timeout teardown", pid)
		}
	}
	t.Log("process_tree_cleanup=PASS")
}

func buildStalledPythonFixture(t *testing.T, packageDir string) string {
	t.Helper()
	if err := os.MkdirAll(packageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	helperSource := `package main

import (
	"os"
	"os/exec"
	"strconv"
	"time"
)

func main() {
	marker := os.Getenv("N3_STARTUP_MARKER")
	if marker == "" {
		marker = os.Getenv("N3_DIR_MARKER")
	}
	_ = os.WriteFile(marker+".started", []byte(strconv.Itoa(os.Getpid())), 0o644)
	cmd := exec.Command(os.Getenv("COMSPEC"), "/d", "/c", "ping -n 31 127.0.0.1 >nul")
	if err := cmd.Start(); err == nil {
		go func() {
			_ = cmd.Wait()
		}()
	}
	if cmd.Process != nil {
		_ = os.WriteFile(marker, []byte(strconv.Itoa(cmd.Process.Pid)+","+strconv.Itoa(os.Getpid())), 0o644)
	}
	time.Sleep(30 * time.Second)
}
`
	if err := os.WriteFile(filepath.Join(packageDir, "main.go"),
		[]byte(helperSource), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageDir, "go.mod"),
		[]byte("module stallfixture\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(filepath.Dir(packageDir), "stalled-python.exe")
	build := exec.Command("go", "build", "-o", script, ".")
	build.Dir = packageDir
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build startup-hang fixture: %v\n%s", err, output)
	}
	return script
}

func processAlive(pid int) bool {
	if runtime.GOOS == "windows" {
		output, err := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid),
			"/FO", "CSV", "/NH").Output()
		if err != nil {
			return true
		}
		return strings.Contains(string(output), strconv.Itoa(pid))
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	process.Release()
	return process.Signal(syscall.Signal(0)) == nil
}

func waitForProcessExit(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for processAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
}

func TestBridgeUsesInjectedEnvironment(t *testing.T) {
	root := t.TempDir()
	moduleDir := filepath.Join(root, "ojw")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := `import json
import os
import sys

json.load(sys.stdin)
print("DEPLOYFIX_SANDBOX_RESULT=" + json.dumps({
    "ok": True,
    "exit_code": 0,
    "stdout": os.environ.get("N3_INJECTED", "missing"),
    "stderr": "",
    "sandboxed": True,
}))
`
	if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	lookups := 0
	runner := &sandboxadapter.BridgeRunner{Python: bridgeTestPython(t), Env: func(key string) string {
		lookups++
		switch key {
		case "DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH":
			return root
		case "N3_INJECTED":
			return "injected-ok"
		}
		return os.Getenv(key)
	}}
	result, err := runner.RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: t.TempDir(), TimeoutSeconds: 2,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Stdout != "injected-ok" || lookups == 0 {
		t.Fatalf("injected Env not used: stdout=%q lookups=%d", result.Stdout, lookups)
	}
}

func TestBridgeRealPackageLayoutImportsOJWBridge(t *testing.T) {
	python := bridgeTestPython(t)
	pythonRoot, err := filepath.Abs(filepath.Join("..", "..", "python"))
	if err != nil {
		t.Fatal(err)
	}
	runner := &sandboxadapter.BridgeRunner{
		Python: python,
		Env: bridgeTestEnvironment(map[string]string{
			"DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH": pythonRoot,
			"DEPLOYFIX_JIUWEN_SANDBOX":            "0",
		}),
	}
	_, err = runner.RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: t.TempDir(), TimeoutSeconds: 5,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "sandbox_gate_closed") &&
		!strings.Contains(err.Error(), "SANDBOX_UNAVAILABLE") {
		t.Fatalf("want real bridge gate refusal, got %v", err)
	}
}

func TestBridgeRejectsDuplicateResultFrames(t *testing.T) {
	root := t.TempDir()
	python := bridgeTestPython(t)
	moduleDir := filepath.Join(root, "ojw")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := `import sys
sys.stdin.read()
frame = 'DEPLOYFIX_SANDBOX_RESULT={"ok":true,"exit_code":0,"stdout":"too-many","sandboxed":true}'
print(frame)
print(frame)
`
	if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &sandboxadapter.BridgeRunner{Python: python, Env: bridgeTestEnvironment(map[string]string{
		"DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH": root,
	})}
	_, err := runner.RunSandbox(tools.SandboxCommand{
		Argv: []string{"true"}, Tier: 2, Dir: t.TempDir(), TimeoutSeconds: 2,
	}, nil)
	if !errors.Is(err, sandboxadapter.ErrSandboxUnavailable) ||
		!strings.Contains(err.Error(), "multiple sandbox response frames") {
		t.Fatalf("duplicate frames must fail closed, got %v", err)
	}
}

func TestObsoleteBridgeRefusesTier3(t *testing.T) {
	t.Skip("superseded by tools-level TestT3RefusedBeforeHostWhenSandboxSinkDisabled")
	root := t.TempDir()
	python := filepath.Join(root, "python-must-not-start")
	_, err := (&sandboxadapter.BridgeRunner{Python: python}).RunSandbox(tools.SandboxCommand{
		Argv: []string{"rm", "-rf", "/"}, Tier: 3, Dir: root, TimeoutSeconds: 1,
	}, nil)
	if !errors.Is(err, sandboxadapter.ErrTier3NeverAuto) {
		t.Fatalf("Tier3 error = %v", err)
	}
	if _, statErr := os.Stat(python); !os.IsNotExist(statErr) {
		t.Fatalf("Tier3 started interpreter: %v", statErr)
	}
	t.Log("t3_bridge_executions=0")
}
