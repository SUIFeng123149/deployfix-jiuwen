//go:build !windows

package proc_test

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"deployfix/src/internal/proc"
)

// readPidFile 等到 pid 文件出现并读出 pid（孙进程先写文件再睡，理论上瞬时可见）。
func readPidFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			text := strings.TrimSpace(string(raw))
			if text != "" {
				pid, err := strconv.Atoi(text)
				if err == nil && pid > 0 {
					return pid
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("等不到孙进程的 pid 文件：%s", path)
	return 0
}

// pidAlive 用 0 号信号问「还活着吗」（POSIX；Windows 上这几条测试会 skip）。
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, syscall.Signal(0)) == nil
}

// waitDead 在 timeout 内等进程消失；返回真正消失耗时（等不到返回负值）。
func waitDead(pid int, timeout time.Duration) time.Duration {
	begin := time.Now()
	for time.Since(begin) < timeout {
		if !pidAlive(pid) {
			return time.Since(begin)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return -1
}

func TestRunTextTimeoutKillsGrandchildren(t *testing.T) {
	if proc.NativeWindows {
		t.Skip("这条用 POSIX shell 造孙进程；Windows 侧由 acceptance/70 真机覆盖")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	begin := time.Now()
	_, err := proc.RunText(
		[]string{"/bin/sh", "-c", `sleep 30 >/dev/null 2>&1 & echo $! > "$1"; wait`, "sh", pidFile},
		proc.Options{Timeout: 400 * time.Millisecond, Dir: dir})
	elapsed := time.Since(begin)
	if !errors.Is(err, proc.ErrTimeout) {
		t.Fatalf("期望 ErrTimeout，实际 %v（耗时 %v）", err, elapsed)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("超时没生效（耗时 %v）", elapsed)
	}
	pid := readPidFile(t, pidFile)
	if waited := waitDead(pid, 5*time.Second); waited < 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL) // 收尾：别把孙进程留在机器上
		t.Fatalf("超时之后孙进程 %d 还活着 —— 只砍了直接子进程（就是这次要修的那条）", pid)
	}
}

// TestRunStreamingTimeoutKillsGrandchildren 是同一判据的流式那条路
// （exec_command 前台走的是它）。
func TestRunStreamingTimeoutKillsGrandchildren(t *testing.T) {
	if proc.NativeWindows {
		t.Skip("这条用 POSIX shell 造孙进程；Windows 侧由 acceptance/70 真机覆盖")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	_, err := proc.RunStreaming(
		[]string{"/bin/sh", "-c", `sleep 30 >/dev/null 2>&1 & echo $! > "$1"; echo started; wait`, "sh", pidFile},
		proc.StreamOptions{Options: proc.Options{Timeout: 400 * time.Millisecond, Dir: dir}})
	if !errors.Is(err, proc.ErrTimeout) {
		t.Fatalf("期望 ErrTimeout，实际 %v", err)
	}
	pid := readPidFile(t, pidFile)
	if waited := waitDead(pid, 5*time.Second); waited < 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("流式这条路超时之后孙进程 %d 还活着", pid)
	}
}

func TestRunTextSuccessLeavesBackgroundProcessAlone(t *testing.T) {
	if proc.NativeWindows {
		t.Skip("这条用 POSIX shell 造孙进程；Windows 侧由 acceptance/70 真机覆盖")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	res, err := proc.RunText(
		[]string{"/bin/sh", "-c", `sleep 30 >/dev/null 2>&1 & echo $! > "$1"`, "sh", pidFile},
		proc.Options{Timeout: 30 * time.Second, Dir: dir})
	if err != nil {
		t.Fatalf("命令本身不该报错：%v", err)
	}
	if res.ReturnCode != 0 {
		t.Fatalf("退出码 = %d", res.ReturnCode)
	}
	pid := readPidFile(t, pidFile)
	defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
	if !pidAlive(pid) {
		t.Fatalf("命令正常结束不该带走后台进程 %d（这是 nohup server & 的用法）", pid)
	}
}

func TestRunTextTimeoutKillsDetachedGrandchild(t *testing.T) {
	if proc.NativeWindows {
		t.Skip("这条用 POSIX shell + setsid；Windows 侧由 acceptance/70 真机覆盖")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "detached.pid")
	_, err := proc.RunText(
		[]string{"/bin/sh", "-c", `setsid sleep 30 >/dev/null 2>&1 & echo $! > "$1"; wait`, "sh", pidFile},
		proc.Options{Timeout: 400 * time.Millisecond, Dir: dir})
	if !errors.Is(err, proc.ErrTimeout) {
		t.Fatalf("期望 ErrTimeout，实际 %v", err)
	}
	pid := readPidFile(t, pidFile)
	// 先确认它真的跑出组外了（否则这条测试与上一条重名、白测）
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		t.Logf("孙进程 %d 已另起会话（pgid=%d = 自己），进程组那条路收不到它", pid, pgid)
	}
	if waited := waitDead(pid, 5*time.Second); waited < 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("超时之后**另起会话的**孙进程 %d 还活着 —— 只按进程组杀收不到它", pid)
	}
}
