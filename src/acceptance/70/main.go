// Command 70 —— 超时那一刀要砍**整棵树**的真机验收（v0.56.114，现场 se12c916940 的另一半）。
//
// 现场那 878 秒里，真正在改宿主机的是**孙进程**：docker.exe 被 kill 之后，插件
// docker-compose.exe 仍攥着管道继续建容器（工具"已超时"返回 9 秒后，它建的两个容器才
// 出现在日志里）。v0.56.113 修的是"不再等它"（WaitDelay），这一版修的是"把它一起收掉"：
// POSIX 用进程组（Setpgid + kill(-pid)），Windows 用 **Job Object**（TerminateJobObject）。
//
// **为什么要真机判据**：Windows 上"杀一个进程 ≠ 杀它的后代"是 CreateProcess 的语义，
// 单测（Linux）跑的是 fork/exec —— 两边机制完全不同，只有在这台机器上真跑才知道
// job object 那条路接没接上。Linux 单测那边由 tree_test.go 的三条兜着。
//
// 判据（三条 + 一条锚点）：
//
//	①.1 超时 ⇒ **孙进程也死**（修前：它照跑；这是本版要修的那一条）
//	①.2 对照/非假绿锚点：同一条命令**正常结束** ⇒ 孙进程**还活着**
//	     （证明 ①.1 读到的那个 pid 是真的；同时钉住"正常退出不杀后代"这条有意语义 ——
//	      没有它，KILL_ON_JOB_CLOSE 那种"连正常结束也杀"的写法会悄悄通过）
//	①.3 回归：普通命令 ⇒ 退出码 0、≤ 5s、输出完整
//	①.4 流式那条路（exec_command 前台走它）同一判据：超时后孙进程也死
//
// **存活判定不走 winhost.PidAlive**（见 alive_posix.go）：WSL 里它是 interop 模式、查的是
// Windows 进程表 ⇒ Linux pid 永远查不到 ⇒ ①.1 假绿 / ①.2 必红。验收只能直接问本平台。
//
// 孙进程用**本程序自己**造（--hold / --spawn），不依赖 ping/sleep/taskkill 之外的任何外部命令 ——
// 判据不能因为"这台机器上没有某个命令"而变绿或变红。
//
// 纪律：零出网、零 docker、零监听端口；子进程全走 internal/proc。通过判据：最后一行
// ACCEPT_RESULT=PASS 且退出码 0。
//
// 跑法：
//
//	bash /mnt/d/.new_project/_scratch/run_all_acceptance.sh            # ACCEPT_ONLY=70（Linux）
//	powershell -NoProfile -ExecutionPolicy Bypass -File D:\.new_project\_scratch\round_acceptsweep\run_windows_accept.ps1 70
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/proc"
)

var failures []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func main() {
	if len(os.Args) > 1 {
		os.Exit(helperMode(os.Args[1:]))
	}

	exe, err := os.Executable()
	if err != nil {
		fmt.Println("FAIL  取自身路径:", err)
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "df-acc70-")
	if err != nil {
		fmt.Println("FAIL  建临时目录:", err)
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	fmt.Printf("本程序：%s\n临时目录：%s\n平台：%s/%s\n\n", exe, dir, runtime.GOOS, runtime.GOARCH)

	// ①.1 超时 ⇒ 孙进程也死
	fmt.Println("①.1 超时（1s）⇒ 直接子进程与孙进程**一起**被收掉")
	pidFile := filepath.Join(dir, "grandchild-timeout.pid")
	begin := time.Now()
	_, runErr := proc.RunText([]string{exe, "--spawn", "20", "20", pidFile},
		proc.Options{Timeout: 1 * time.Second, Dir: dir})
	elapsed := time.Since(begin)
	check("①.1.1 返回 proc.ErrTimeout", errors.Is(runErr, proc.ErrTimeout),
		fmt.Sprintf("err=%v 耗时=%v", runErr, elapsed))
	check("①.1.2 及时返回（≤ 5s）", elapsed <= 5*time.Second, elapsed.String())
	grandPID := readPid(pidFile, 5*time.Second)
	check("①.1.3 读到了孙进程 pid", grandPID > 0, fmt.Sprintf("pid=%d", grandPID))
	if grandPID > 0 {
		waited := waitGone(grandPID, 8*time.Second)
		check("①.1.4 **孙进程真的死了**（修前它照跑）", waited >= 0,
			fmt.Sprintf("孙进程 %d 在 8s 内仍活着", grandPID))
		if waited >= 0 {
			fmt.Printf("      └ 孙进程消失耗时：%v\n", waited)
		}
		forceKill(grandPID) // 兜底：判据红的时候别把进程留在机器上
	}

	// ①.2 对照（非假绿锚点）：正常结束 ⇒ 孙进程照旧活着
	fmt.Println("\n①.2 对照：命令**正常结束**（不带超时命中）⇒ 孙进程必须还活着")
	pidFile2 := filepath.Join(dir, "grandchild-normal.pid")
	res, err2 := proc.RunText([]string{exe, "--spawn", "20", "1", pidFile2},
		proc.Options{Timeout: 60 * time.Second, Dir: dir})
	check("①.2.1 命令正常结束（rc=0、不报错）",
		err2 == nil && res != nil && res.ReturnCode == 0,
		fmt.Sprintf("err=%v", err2))
	alivePID := readPid(pidFile2, 5*time.Second)
	check("①.2.2 读到孙进程 pid", alivePID > 0, fmt.Sprintf("pid=%d", alivePID))
	if alivePID > 0 {
		check("①.2.3 孙进程**还活着**（正常结束不该带走后代：nohup server & 的语义）",
			pidAlive(alivePID), fmt.Sprintf("pid=%d 已经不在了", alivePID))
		forceKill(alivePID)
		check("①.2.4 收尾：对照用的孙进程已被清掉", waitGone(alivePID, 5*time.Second) >= 0,
			fmt.Sprintf("pid=%d 还在", alivePID))
	}

	// ①.3 回归：普通命令照旧
	fmt.Println("\n①.3 回归：普通命令（1s）不受影响")
	begin = time.Now()
	plain, err3 := proc.RunText([]string{exe, "--hold", "1"}, proc.Options{Timeout: 30 * time.Second, Dir: dir})
	elapsed = time.Since(begin)
	check("①.3.1 rc=0 且不报错", err3 == nil && plain != nil && plain.ReturnCode == 0,
		fmt.Sprintf("err=%v rc=%v", err3, plain))
	check("①.3.2 ≤ 5s 且 stdout 完整", elapsed <= 5*time.Second && plain != nil &&
		strings.Contains(plain.Stdout, "hold-done"), fmt.Sprintf("耗时=%v out=%q", elapsed, safeOut(plain)))

	// ①.4 流式那条路：同一判据
	fmt.Println("\n①.4 流式（exec_command 前台走它）超时 ⇒ 孙进程也死")
	pidFile3 := filepath.Join(dir, "grandchild-stream.pid")
	begin = time.Now()
	_, streamErr := proc.RunStreaming([]string{exe, "--spawn", "20", "20", pidFile3},
		proc.StreamOptions{Options: proc.Options{Timeout: 1 * time.Second, Dir: dir}})
	check("①.4.1 返回 proc.ErrTimeout 且及时", errors.Is(streamErr, proc.ErrTimeout) &&
		time.Since(begin) <= 5*time.Second, fmt.Sprintf("err=%v 耗时=%v", streamErr, time.Since(begin)))
	streamPID := readPid(pidFile3, 5*time.Second)
	check("①.4.2 读到孙进程 pid", streamPID > 0, fmt.Sprintf("pid=%d", streamPID))
	if streamPID > 0 {
		check("①.4.3 孙进程真的死了", waitGone(streamPID, 8*time.Second) >= 0,
			fmt.Sprintf("孙进程 %d 在 8s 内仍活着", streamPID))
		forceKill(streamPID)
	}

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("ACCEPT_RESULT=PASS（%d 条判据全绿）\n", checks)
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d/%d 条红：%s）\n", len(failures), checks, strings.Join(failures, "、"))
	os.Exit(1)
}

// helperMode 是"孙进程/子进程"那几条路（本程序自己当样例，不依赖外部命令）：
//
//	--hold N              睡 N 秒后退出（并打印 hold-done）
//	--spawn A B <pidfile> 先起一个 --hold A 的**孙进程**、把它的 pid 写进文件，自己睡 B 秒
func helperMode(args []string) int {
	switch args[0] {
	case "--hold":
		seconds := atoiOr(args, 1, 1)
		time.Sleep(time.Duration(seconds) * time.Second)
		fmt.Println("hold-done")
		return 0
	case "--spawn":
		childSeconds := atoiOr(args, 1, 1)
		selfSeconds := atoiOr(args, 2, 1)
		if len(args) < 4 {
			fmt.Println("--spawn 需要 <childSeconds> <selfSeconds> <pidfile>")
			return 2
		}
		exe, err := os.Executable()
		if err != nil {
			return 2
		}
		child, err := proc.Start([]string{exe, "--hold", strconv.Itoa(childSeconds)},
			proc.Options{}, os.Stdout)
		if err != nil {
			fmt.Println("起孙进程失败:", err)
			return 2
		}
		if err := os.WriteFile(args[3], []byte(strconv.Itoa(child.PID())), 0o644); err != nil {
			fmt.Println("写 pid 文件失败:", err)
			return 2
		}
		time.Sleep(time.Duration(selfSeconds) * time.Second)
		return 0
	default:
		fmt.Println("未知子模式:", args[0])
		return 2
	}
}

func atoiOr(args []string, index int, fallback int) int {
	if len(args) <= index {
		return fallback
	}
	value, err := strconv.Atoi(args[index])
	if err != nil {
		return fallback
	}
	return value
}

func readPid(path string, timeout time.Duration) int {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return 0
}

func waitGone(pid int, timeout time.Duration) time.Duration {
	begin := time.Now()
	for time.Since(begin) < timeout {
		if !pidAlive(pid) {
			return time.Since(begin)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return -1
}

func forceKill(pid int) {
	if pid <= 0 {
		return
	}
	if runtime.GOOS == "windows" {
		_, _ = proc.RunText([]string{"taskkill", "/F", "/PID", strconv.Itoa(pid)}, proc.Options{Timeout: 15 * time.Second})
		return
	}
	_, _ = proc.RunText([]string{"kill", "-9", strconv.Itoa(pid)}, proc.Options{Timeout: 15 * time.Second})
}

func safeOut(result *proc.Result) string {
	if result == nil {
		return ""
	}
	return strings.TrimSpace(result.Stdout + result.Stderr)
}
