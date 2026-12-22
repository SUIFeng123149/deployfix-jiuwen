package sandboxadapter

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func startTrackedSleepingProcess(t *testing.T) windowsProcessIdentity {
	t.Helper()
	cmd := exec.Command(os.Getenv("COMSPEC"), "/d", "/c", "ping -n 31 127.0.0.1 >nul")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	identity, err := captureWindowsIdentity(uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return identity
}

func TestTimeoutHookObservesLiveDescendantBeforeCleanupReturns(t *testing.T) {
	child := startTrackedSleepingProcess(t)
	tracker, err := newWindowsProcessTracker()
	if err != nil {
		t.Fatal(err)
	}
	root := child
	tracker.attached = true
	tracker.scanDone = make(chan struct{})
	tracker.targets = []windowsProcessIdentity{root, child}
	close(tracker.scanDone)
	monitor := tracker.monitor(nil, root)
	hookCalled := false
	leaseStopped := false
	var hookDeadline time.Time
	monitorCleanupHook = func(result cleanupMonitorResult, deadline time.Time) {
		hookCalled = true
		hookDeadline = deadline
		leaseStopped = result.lease.identities()[1] == child
		if time.Now().Before(deadline) {
			t.Errorf("timeout hook fired before deadline")
		}
	}
	t.Cleanup(func() { monitorCleanupHook = nil })
	if monitor.report == nil || monitor.lease == nil {
		t.Fatal("monitor did not expose its timeout observation lease")
	}
	wantDeadline := time.Now()
	monitorCleanupHook(monitor, wantDeadline)
	if !processAliveForTest(t, child.pid) {
		t.Errorf("timeout hook could not independently observe live descendant %d", child.pid)
	}
	if hookDeadline != wantDeadline {
		t.Fatalf("timeout hook deadline = %s, want %s", hookDeadline, wantDeadline)
	}
	monitor.stopMonitoring()
	monitor.finish()
	if !hookCalled || !leaseStopped {
		t.Fatalf("timeout hook not exercised: called=%v leaseStopped=%v", hookCalled, leaseStopped)
	}
	t.Logf("timeout_hook_live_descendant=%d status=%s", child.pid, monitor.report.String())
}

func TestWindowsWaitStatusClassifiesAbandonedAsExited(t *testing.T) {
	if !windowsWaitExited(windowsAbandoned) {
		t.Fatal("WAIT_ABANDONED_0 must mean the process exited")
	}
	if windowsWaitExited(windowsStillActive) || windowsWaitExited(258) {
		t.Fatal("still-active status must not mean exited")
	}
}

func TestZeroWaitTerminateFailureIsPropagated(t *testing.T) {
	process := startTrackedSleepingProcess(t)
	original := terminateProcess
	terminateProcess = func(uintptr, uint32) (bool, error) {
		return false, syscall.ERROR_ACCESS_DENIED
	}
	t.Cleanup(func() { terminateProcess = original })
	err := terminateWindowsIdentityWithin(process, 0)
	if err == nil || !strings.Contains(err.Error(), "Access is denied") {
		t.Fatalf("zero-wait TerminateProcess error was lost: %v", err)
	}
}

func writeTimeoutDiagnosticFixture(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	moduleDir := filepath.Join(root, "ojw")
	if err := os.MkdirAll(moduleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(root, "helper.exe")
	source := `package main
import ("os"; "time")
func main() {
	_ = os.WriteFile(os.Getenv("N3_ROUND4_MARKER"), []byte("started"), 0o644)
	time.Sleep(30 * time.Second)
}`
	if err := os.WriteFile(filepath.Join(root, "helper.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", helper, filepath.Join(root, "helper.go"))
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build timeout helper: %v\n%s", err, output)
	}
	script := `import json
import os
import subprocess
import sys

json.load(sys.stdin)
child = subprocess.Popen([os.environ["N3_ROUND4_HELPER"]])
with open(os.environ["N3_ROUND4_MARKER"], "w", encoding="utf-8") as out:
    out.write(str(os.getpid()) + "," + str(child.pid))
import time
time.sleep(30)
`
	if err := os.WriteFile(filepath.Join(moduleDir, "sandbox_bridge.py"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, helper
}

func TestTimeoutJobContainsProcessTreeWithoutAmbientScan(t *testing.T) {
	if testing.Short() {
		t.Skip("process fixture")
	}
	root, helper := writeTimeoutDiagnosticFixture(t)
	marker := filepath.Join(root, "pids")
	start := time.Now()
	_, err := (&BridgeRunner{Env: func(key string) string {
		switch key {
		case "DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH":
			return root
		case "N3_ROUND4_MARKER":
			return marker
		case "N3_ROUND4_HELPER":
			return helper
		default:
			return os.Getenv(key)
		}
	}}).runSandboxForRound4(marker)
	t.Logf("timeout_fixture_elapsed=%s", time.Since(start))
	if !errors.Is(err, ErrSandboxUnavailable) {
		t.Fatalf("timeout must remain a refusal, got %v", err)
	}
	if !strings.Contains(err.Error(), "cleanup=verified") {
		t.Fatalf("job teardown was not confirmed: %v", err)
	}
	data, readErr := os.ReadFile(marker)
	if readErr == nil {
		for _, raw := range strings.Split(string(data), ",") {
			pid, _ := strconv.Atoi(strings.TrimSpace(raw))
			if pid != 0 && processAliveForTest(t, uint32(pid)) {
				t.Fatalf("job descendant %d survived timeout cleanup", pid)
			}
		}
	}
	waitForProcessPathRelease(t, helper)
	t.Log("timeout_job_descendant_cleanup=PASS")
}

func waitForProcessPathRelease(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		file, err := os.OpenFile(path, os.O_RDWR, 0)
		if err == nil {
			file.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process tree did not release fixture %s", path)
}

func TestCleanupReportNeverClaimsSuccessForUnconfirmedTerminate(t *testing.T) {
	report := processCleanupReport{status: cleanupRefused, reason: "TerminateProcess failed"}
	if strings.Contains(report.String(), "cleanup=verified") ||
		!strings.Contains(report.String(), "cleanup=not-confirmed") {
		t.Fatalf("unconfirmed cleanup report = %s", report.String())
	}
}
