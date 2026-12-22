// Command 69 —— `internal/proc.RunText` 的**收尾有界**真机验收（2026-10-22 现场 `se12c916940`）。
//
// 现场（DeepTutor 部署，42m01s 里 71% 在两处）：`docker pull` 直连 914s；第一次 `verify_probe`
// **878s** —— 而它给的预算只有 300s。原因不是"docker 慢"，是**超时之后还要无限等**：
// `exec.CommandContext` 超时只 kill **直接子进程**（`docker.exe`），它拉起的插件
// （`C:\Program Files\Docker\cli-plugins\docker-compose.exe`）攥着同一个管道写端；而
// `RunText` 把子进程输出接到 `bytes.Buffer` ⇒ `exec` 内部有一个拷贝 goroutine，`Wait()`
// 要等它读到 EOF ⇒ 300s 的预算变成 878s。`docs/dev/go-lessons.md` 第 281 条是同一个坑的
// 另一条路（当时只修了 `RunStreaming` 的 `DrainGrace`，`RunText` 这条路没修）。
//
// 修法（本程序验收的那一条）：`Options.DrainGrace` → `exec.Cmd.WaitDelay`，**只对
// `Timeout > 0` 生效**；无超时的调用保持"读到 EOF"的老语义（金标冻着"输出一个字节不少"）。
//
// **为什么要真机判据**：这台机器上"孙进程攥着管道"的机制是 Windows 的（TerminateProcess 只杀
// 一个进程；句柄继承靠 inherit flag），Linux 单测那边是 POSIX 的 fork/exec —— 两边机制不同，
// 只有真跑才知道那条刹车在 Windows 上接没接上（Linux 单测实测 10.00s → 1.30s）。
//
// 判据（四种形状，**两两对照**：①.3 是 ①.1 / ①.2 的**非假绿锚点**）：
//
//	①.1 超时 + 孙进程攥管道   ⇒ ≤ 4.5s 返回 + `proc.ErrTimeout`（不修的话要等孙进程 6s）
//	①.2 自己正常退出 + 孙进程攥管道 ⇒ ≤ 4.5s + 退出码 0 + **不报错**（WaitDelay 只丢尾巴，不丢结论）
//	①.3 对照：同一条命令**不给超时** ⇒ ≥ 5s（证明孙进程**真的**攥着管道；同时登记"无超时的调用
//	    仍读到 EOF"这条有意边界 —— 没有它，①.1 / ①.2 的"快"可能只是因为孙进程根本没继承句柄）
//	①.4 回归：普通命令 ⇒ 输出完整、退出码 0、≤ 3s
//
// 孙进程用**本程序自己**（`--hold-pipe N`）造，**不依赖 ping/sleep 这些外部命令** ——
// 判据不能因为"这台机器上没有某个命令"而变绿或变红。
//
// 纪律：零出网、零 docker、零监听端口；唯一的子进程是它自己（`internal/proc` 起，
// 全树守卫 `TestNoBareExecOutsideProcPackage` 盯着）。通过判据：最后一行
// `ACCEPT_RESULT=PASS` 且退出码 0。
//
// 跑法：
//
//	bash /mnt/d/.new_project/_scratch/run_all_acceptance.sh          # ACCEPT_ONLY=69 只跑本程序（Linux）
//	powershell -NoProfile -ExecutionPolicy Bypass -File D:\.new_project\_scratch\round_acceptsweep\run_windows_accept.ps1 69
package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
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

// holdSeconds 是"孙进程攥着管道"的时间：要显著大于"超时（1s）+ 收尾宽限（1s）+ 余量"，
// 也要小到让整个验收程序几十秒内跑完。
const holdSeconds = 6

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
	fmt.Printf("本程序：%s（hold=%ds）\n\n", exe, holdSeconds)

	fmt.Println("① `RunText` 的收尾有界（超时只 kill 直接子进程，孙进程仍攥着管道）")
	checkTimeoutWithGrandchild(exe)
	checkSuccessWithOrphanWriter(exe)
	checkControlNoTimeout(exe)
	checkPlainCommand()

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("（共 %d 条判据全部通过）\n", checks)
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d/%d 条不通过：%v）\n", len(failures), checks, failures)
	os.Exit(1)
}

// helperMode 是"孙进程"那几种形状（本程序自己既是判据、又是样例 —— 不依赖外部命令）。
func helperMode(args []string) int {
	seconds := holdSeconds
	if len(args) > 1 {
		if parsed, err := strconv.Atoi(args[1]); err == nil && parsed > 0 {
			seconds = parsed
		}
	}
	self, err := os.Executable()
	if err != nil {
		return 2
	}
	switch args[0] {
	case "--hold-pipe":
		// 什么都不做、什么都不写：只保证**这个进程活着**，于是那个继承来的管道写端也活着。
		time.Sleep(time.Duration(seconds) * time.Second)
		return 0
	case "--spawn-hold":
		// 直接子进程：拉起孙进程（stdout 显式指向**我自己的 stdout**，也就是外层那条管道），
		// 然后等它 —— 外层 kill 我之后，它仍然攥着写端（这就是现场的形状）。
		child, err := proc.Start([]string{self, "--hold-pipe", strconv.Itoa(seconds)},
			proc.Options{}, os.Stdout)
		if err != nil {
			return 2
		}
		child.Wait()
		return 0
	case "--spawn-detach":
		// 直接子进程：拉起孙进程后**自己先走** —— 用来验"子进程正常退出、孙进程还攥着管道"。
		if _, err := proc.Start([]string{self, "--hold-pipe", strconv.Itoa(seconds)},
			proc.Options{}, os.Stdout); err != nil {
			return 2
		}
		return 0
	}
	return 2
}

// checkTimeoutWithGrandchild 是主线判据：1s 的超时必须在 ~2s 内回来。
func checkTimeoutWithGrandchild(exe string) {
	begin := time.Now()
	_, err := proc.RunText([]string{exe, "--spawn-hold", strconv.Itoa(holdSeconds)},
		proc.Options{Timeout: time.Second})
	elapsed := time.Since(begin)
	check("①.1 超时 + 孙进程攥管道 ⇒ 及时返回且回 ErrTimeout",
		errors.Is(err, proc.ErrTimeout) && elapsed <= 4500*time.Millisecond,
		fmt.Sprintf("err=%v 耗时=%v（期望 ErrTimeout、≤4.5s；不修要等 %ds）", err, elapsed.Round(time.Millisecond), holdSeconds))
}

// checkSuccessWithOrphanWriter 钉"退出码是 0 就不能报错"：WaitDelay 只放弃尾巴，不改结论。
func checkSuccessWithOrphanWriter(exe string) {
	begin := time.Now()
	res, err := proc.RunText([]string{exe, "--spawn-detach", strconv.Itoa(holdSeconds)},
		proc.Options{Timeout: 30 * time.Second})
	elapsed := time.Since(begin)
	code := -1
	if res != nil {
		code = res.ReturnCode
	}
	check("①.2 自己正常退出 + 孙进程攥管道 ⇒ 及时返回 + 退出码 0 + 不报错",
		err == nil && code == 0 && elapsed <= 4500*time.Millisecond,
		fmt.Sprintf("err=%v rc=%d 耗时=%v（期望 nil/0/≤4.5s）", err, code, elapsed.Round(time.Millisecond)))
}

// checkControlNoTimeout 是**非假绿锚点**：同一条命令不给超时就必须老实等满 hold 秒。
//
// 它同时是"有意边界"的登记：无超时的调用**仍然**读到 EOF（改老语义会让整棵金标
// "输出一个字节不少"的约定失效）。如果这条不慢，说明这台机器上孙进程根本没继承管道 ——
// 那 ①.1 / ①.2 的"快"就是空转，必须响亮地红，而不是当成功。
func checkControlNoTimeout(exe string) {
	begin := time.Now()
	res, err := proc.RunText([]string{exe, "--spawn-hold", strconv.Itoa(holdSeconds)},
		proc.Options{})
	elapsed := time.Since(begin)
	code := -1
	if res != nil {
		code = res.ReturnCode
	}
	check("①.3 对照：同一条命令**不给超时** ⇒ 等满孙进程（证明它真的攥着管道；无超时仍读到 EOF）",
		err == nil && code == 0 && elapsed >= 5*time.Second,
		fmt.Sprintf("err=%v rc=%d 耗时=%v（期望 nil/0/≥5s —— 快了说明孙进程没继承句柄，①.1/①.2 就成了假绿）",
			err, code, elapsed.Round(time.Millisecond)))
}

// checkPlainCommand 是回归：加了刹车不能把普通命令的时延与输出搞坏。
func checkPlainCommand() {
	begin := time.Now()
	res, err := proc.RunText([]string{os.Args[0], "--hold-pipe", "1"},
		proc.Options{Timeout: 30 * time.Second})
	elapsed := time.Since(begin)
	code := -1
	if res != nil {
		code = res.ReturnCode
	}
	check("①.4 回归：普通命令（跑满 1s、不碰管道）⇒ 退出码 0、不报错、不被刹车误伤",
		err == nil && code == 0 && elapsed <= 3*time.Second,
		fmt.Sprintf("err=%v rc=%d 耗时=%v", err, code, elapsed.Round(time.Millisecond)))
}
