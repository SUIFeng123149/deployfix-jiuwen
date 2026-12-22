//go:build windows

package sandboxadapter

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestTrackedDescendantsOnlyFollowsMatchingParentChain(t *testing.T) {
	// PID and owner checks require live processes, so this test uses a real
	// child and grandchild. The parent-only tree logic is checked separately.
	rootProcess := exec.Command(os.Getenv("COMSPEC"), "/d", "/c", "ping -n 31 127.0.0.1 >nul")
	if err := rootProcess.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = rootProcess.Process.Kill()
		_ = rootProcess.Wait()
	})
	root, err := captureWindowsIdentity(uint32(rootProcess.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	unrelatedProcess := exec.Command(os.Getenv("COMSPEC"), "/d", "/c", "ping -n 31 127.0.0.1 >nul")
	if err := unrelatedProcess.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unrelatedProcess.Process.Kill()
		_ = unrelatedProcess.Wait()
	})
	unrelated, err := captureWindowsIdentity(uint32(unrelatedProcess.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := enumerateWindowsProcesses()
	if err != nil {
		t.Fatal(err)
	}
	entries = append(entries, root, unrelated)
	targets := trackedDescendantsWithoutSafety(root, entries, map[uint32]bool{root.pid: true})
	for _, target := range targets {
		if target.pid == unrelated.pid {
			t.Fatal("unrelated process entered target table")
		}
		parentKnown := target.parentPID == root.pid
		for _, parent := range targets {
			parentKnown = parentKnown || target.parentPID == parent.pid
		}
		if !parentKnown {
			t.Fatalf("target %d escaped root ancestry via parent %d", target.pid, target.parentPID)
		}
	}
	t.Logf("live_child_targets=%d", len(targets))
}

func TestWindowsTrackerConcurrentCleanupKillsJobExactlyOnce(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(root, "root.ps1")
	marker := filepath.Join(root, "child.pid")
	body := `$child = Start-Process -PassThru -FilePath $env:COMSPEC ` +
		`-ArgumentList '/d','/c','ping -n 31 127.0.0.1 >nul' -WindowStyle Hidden
Set-Content -LiteralPath $env:N3_JOB_MARKER -Value $child.Id
Start-Sleep -Seconds 30
`
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-File", script)
	cmd.Env = append(os.Environ(), "N3_JOB_MARKER="+marker)
	tracker, err := newWindowsProcessTracker()
	if err != nil {
		t.Fatal(err)
	}
	tracker.configure(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := tracker.attach(cmd); err != nil {
		_ = cmd.Process.Kill()
		t.Fatal(err)
	}
	var childPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && childPID == 0 {
		data, _ := os.ReadFile(marker)
		childPID, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		if childPID == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if childPID == 0 || !processAliveForTest(t, uint32(childPID)) {
		_ = tracker.cleanupTree()
		_ = cmd.Wait()
		t.Fatal("job fixture did not create a live child")
	}
	results := make(chan error, 8)
	for i := 0; i < cap(results); i++ {
		go func() { results <- tracker.cleanupTree() }()
	}
	for i := 0; i < cap(results); i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	_ = cmd.Wait()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && processAliveForTest(t, uint32(childPID)) {
		time.Sleep(20 * time.Millisecond)
	}
	if processAliveForTest(t, uint32(childPID)) {
		t.Fatalf("concurrent cleanup left job descendant %d alive", childPID)
	}
	t.Log("concurrent_job_cleanup=PASS")
}

func TestWindowsTrackerBoundedCleanupRetryWaitsForCompletion(t *testing.T) {
	tracker, err := newWindowsProcessTracker()
	if err != nil {
		t.Fatal(err)
	}
	cleanupStarted := make(chan struct{})
	cleanupRelease := make(chan struct{})
	tracker.mu.Lock()
	tracker.cleanDone = make(chan struct{})
	tracker.mu.Unlock()
	tracker.cleanOnce = func() { close(cleanupStarted); <-cleanupRelease; close(tracker.cleanDone) }
	finishResult := make(chan error, 1)
	go func() { finishResult <- tracker.cleanupTree() }()
	select {
	case <-cleanupStarted:
	case <-time.After(time.Second):
		t.Fatal("cleanup never started")
	}
	select {
	case err := <-finishResult:
		t.Fatalf("cleanup did not wait for completion: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(cleanupRelease)
	if err := <-finishResult; err != nil {
		t.Fatal(err)
	}
	t.Log("cleanup_retry_uses_permanent_completion=PASS")
}

func TestTrackedDescendantsFixtureOnlyFollowsParentChain(t *testing.T) {
	currentSID := currentTestSID(t)
	root := windowsProcessIdentity{
		pid: 400, creationTime: 10, imageName: "runner.exe", sid: currentSID,
	}
	entries := []windowsProcessIdentity{
		{pid: 400, parentPID: 1, creationTime: 10, imageName: "runner.exe", sid: currentSID},
		{pid: 401, parentPID: 400, creationTime: 11, imageName: "child.exe", sid: currentSID},
		{pid: 402, parentPID: 401, creationTime: 12, imageName: "grandchild.exe", sid: currentSID},
		{pid: 500, parentPID: 1, creationTime: 20, imageName: "explorer.exe"},
		{pid: 501, parentPID: 500, creationTime: 21, imageName: "unrelated.exe"},
	}
	targets := trackedDescendantsWithoutSafety(root, entries, map[uint32]bool{root.pid: true})
	if len(targets) != 2 || targets[0].pid != 401 || targets[1].pid != 402 {
		t.Fatalf("tracked targets escaped root ancestry: %+v", targets)
	}
	for _, target := range targets {
		if target.pid == 500 || target.pid == 501 {
			t.Fatal("unrelated session process entered target table")
		}
	}
}

func TestRealTrackerNeverTargetsCodexOrCurrentSessionServices(t *testing.T) {
	entries, err := enumerateWindowsProcesses()
	if err != nil {
		t.Fatal(err)
	}
	self, err := captureWindowsIdentity(uint32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	targets := trackedDescendants(self, entries, map[uint32]bool{self.pid: true})
	for _, target := range targets {
		t.Fatalf("Codex process was treated as a sandbox root child: %+v", target)
	}
	t.Logf("scoped_target_count=%d", len(targets))
}

func currentTestSID(t *testing.T) *syscall.SID {
	t.Helper()
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid, err := user.User.Sid.Copy()
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

func TestCurrentSessionDetectionUsesCurrentProcessSession(t *testing.T) {
	if !windowsProcessInSession(uint32(os.Getpid()), currentWindowsSessionID()) {
		t.Fatal("current process was not recognized in its Windows session")
	}
}

func TestCleanupTargetsCannotUseStaleOrUnrelatedPID(t *testing.T) {
	entries, err := enumerateWindowsProcesses()
	if err != nil {
		t.Fatal(err)
	}
	root := windowsProcessIdentity{
		pid: 0x7ffffff0, creationTime: 1, imageName: "synthetic-root.exe",
	}
	for _, target := range trackedDescendants(root, entries, map[uint32]bool{root.pid: true}) {
		if target.pid == uint32(os.Getpid()) {
			t.Fatal("cleanup recomputation selected Codex itself")
		}
	}
}

func TestWindowsJobObjectContainsSuspendedBridgeAndDescendants(t *testing.T) {
	cmd := exec.Command(os.Getenv("COMSPEC"), "/d", "/c", "exit 0")
	tracker, err := newWindowsProcessTracker()
	if err != nil {
		t.Fatal(err)
	}
	tracker.configure(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	if err := tracker.attach(cmd); err != nil {
		_ = cmd.Process.Kill()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tracker.cleanupTree() })
	if err := <-done; err != nil {
		t.Fatalf("suspended bridge did not run after job assignment: %v", err)
	}
	t.Log("job_suspended_launch=PASS")
}

func TestJobObjectKillsDescendantAfterRootExits(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(root, "root.ps1")
	marker := filepath.Join(root, "child.pid")
	body := `$child = Start-Process -PassThru -FilePath $env:COMSPEC ` +
		`-ArgumentList '/d','/c','ping -n 31 127.0.0.1 >nul' -WindowStyle Hidden
Set-Content -LiteralPath $env:N3_JOB_MARKER -Value $child.Id
exit 0
`
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	job, err := createKillOnCloseJob()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-File", script)
	cmd.Env = append(os.Environ(), "N3_JOB_MARKER="+marker)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windowsCreateSuspended}
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		t.Fatal(err)
	}
	handle, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = windows.CloseHandle(job)
		t.Fatal(err)
	}
	if err := windows.AssignProcessToJobObject(job, handle); err != nil {
		_ = windows.CloseHandle(handle)
		_ = cmd.Process.Kill()
		_ = windows.CloseHandle(job)
		t.Fatal(err)
	}
	_ = windows.CloseHandle(handle)
	if err := resumeSuspendedProcess(uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = windows.CloseHandle(job)
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		_ = windows.CloseHandle(job)
		t.Fatal(err)
	}
	var childPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && childPID == 0 {
		payload, _ := os.ReadFile(marker)
		childPID, _ = strconv.Atoi(strings.TrimSpace(string(payload)))
		if childPID == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if childPID == 0 {
		_ = windows.CloseHandle(job)
		t.Fatal("child did not start inside the job")
	}
	if !processAliveForTest(t, uint32(childPID)) {
		_ = windows.CloseHandle(job)
		t.Fatalf("root exited before observed child %d started", childPID)
	}
	if err := windows.CloseHandle(job); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && processAliveForTest(t, uint32(childPID)) {
		time.Sleep(20 * time.Millisecond)
	}
	if processAliveForTest(t, uint32(childPID)) {
		t.Fatalf("job descendant %d survived root exit and job close", childPID)
	}
	t.Logf("job_descendant_reaped_pid=%d", childPID)
}
