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

// 本文件钉的是 v0.56.114 那条：**超时那一刀要砍整棵树**。
//
// 为什么单测必须用「后台孙进程 + pid 文件」这个形状（go-lessons #281 / #295）：
//   - 只 kill 直接子进程时，孙进程照样活着 —— 而它才是真正在改宿主机的那个
//     （现场 se12c916940：docker.exe 被 kill，插件 docker-compose.exe 继续建容器）；
//   - 断言必须落在**孙进程真的死了**上，不能落在「我们回来得快」上（那是 v0.56.113 的判据）。
//
// 样例里为什么把孙进程的输出接到 /dev/null：接管道的话 Wait() 会被那条管道拖住，
// 测到的就是 DrainGrace 的行为（v0.56.113 已覆盖），而不是「树有没有死」。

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

// TestRunTextTimeoutKillsGrandchildren：超时后**孙进程必须也死**。
//
// 修前：只有直接子进程（sh）被 kill，后台那个 sleep 仍活着 —— 现场就是靠这一条把
// 300s 的预算拖成 878s，并且在工具返回之后继续改宿主机。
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

// TestRunTextSuccessLeavesBackgroundProcessAlone 是**反证/非假绿锚点**：
// 命令**正常结束**时，它留下的后台进程必须照旧活着（nohup server & 的用法）。
//
// 没有这一条，「砍树」很容易被做成 KILL_ON_JOB_CLOSE 那种「连正常结束也一起杀」，
// 而那会把「命令退出、服务继续跑」这条产品语义悄悄改掉。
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

// TestRunTextTimeoutKillsDetachedGrandchild：孙进程**自己另起了会话**（setsid）⇒ 它不在父的
// 进程组里，kill(-pgid) 根本收不到它。验收 70 的 ①.1 就是栽在这上面红的（它的孙进程是
// proc.Start 起的，而 proc.Start 恰恰 Setsid —— 那是"妙手退出、服务还在"那条有意语义）。
//
// 这一条钉的是"**先给后代拍快照，再逐个补刀**"那一步：只按进程组杀是不够的。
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
