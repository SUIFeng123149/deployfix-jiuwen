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
)

func TestTerminateWindowsIdentityRejectsReusedPID(t *testing.T) {
	process := exec.Command(os.Getenv("COMSPEC"), "/d", "/c", "ping -n 31 127.0.0.1 >nul")
	process.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windowsCreateNewProcessGroup}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = process.Process.Kill()
		_ = process.Wait()
	})
	pid := uint32(process.Process.Pid)
	var created uint64
	var err error
	for attempt := 0; attempt < 100; attempt++ {
		created, err = processCreationTime(pid)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("capture process creation time: %v", err)
	}
	if err := terminateProcessForTest(pid, created+1); err == nil ||
		!strings.Contains(err.Error(), "identity changed") {
		t.Fatalf("a changed creation time must reject PID teardown, got %v", err)
	}
	if err := terminateProcessForTest(pid, created); err != nil {
		t.Fatalf("terminate matching identity: %v", err)
	}
	if err := process.Wait(); err != nil && !strings.Contains(err.Error(), "exit status") {
		t.Fatalf("reap matching process: %v", err)
	}
}

func processAliveForTest(t *testing.T, pid uint32) bool {
	t.Helper()
	output, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.FormatUint(uint64(pid), 10),
		"/FO", "CSV", "/NH").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(output), strconv.FormatUint(uint64(pid), 10))
}

func TestTerminateWindowsTreeReachesLateDescendantOfExitedRoot(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "late-tree")
	script := filepath.Join(root, "stallfixture")
	if err := os.MkdirAll(script, 0o755); err != nil {
		t.Fatal(err)
	}
	source := `package main

import (
	"os"
	"os/exec"
	"strconv"
)

func main() {
	cmd := exec.Command(os.Getenv("COMSPEC"), "/d", "/c", "ping -n 31 127.0.0.1 >nul")
	if err := cmd.Start(); err != nil {
		os.Exit(1)
	}
	_ = os.WriteFile(os.Getenv("N3_LATE_TREE_MARKER"),
		[]byte(strconv.Itoa(cmd.Process.Pid)), 0o644)
}
`
	if err := os.WriteFile(filepath.Join(script, "main.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(script, "go.mod"),
		[]byte("module latetreefixture\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "late-root.exe")
	build := exec.Command("go", "build", "-o", exe, ".")
	build.Dir = script
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build late-tree fixture: %v\n%s", err, output)
	}
	t.Setenv("N3_LATE_TREE_MARKER", marker)
	cmd := exec.Command(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windowsCreateNewProcessGroup}
	tracker, err := newWindowsProcessTracker()
	if err != nil {
		t.Fatal(err)
	}
	tracker.configure(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := tracker.attach(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if processAliveForTest(t, uint32(cmd.Process.Pid)) {
		t.Fatal("root process is still present at teardown")
	}
	t.Cleanup(func() { tracker.close() })
	var child int
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(marker)
		child, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		if child != 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("fixture did not record descendant")
	}
	if err := tracker.terminateTreeOnly(); err != nil {
		t.Fatalf("terminate recorded tree: %v", err)
	}
	for attempt := 0; attempt < 100 && processAliveForTest(t, uint32(child)); attempt++ {
		time.Sleep(10 * time.Millisecond)
	}
	if processAliveForTest(t, uint32(child)) {
		t.Fatalf("descendant %d survived root exit cleanup", child)
	}
	t.Logf("late_descendant_pid=%d", child)
	t.Log("late_descendant_cleanup=PASS")
}
