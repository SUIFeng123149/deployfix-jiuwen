//go:build !windows

package proc

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// POSIX 侧：**进程组 + 后代快照**，两条一起才是「整棵树」。
//
// Setpgid: true 让子进程自成一个进程组（组长 = 子进程自己），它 fork 出来的后代**默认继承
// 同一个进程组** ⇒ kill(-pid, SIGKILL) 一刀全收。这是常态（docker.exe → 插件
// docker-compose.exe 就在同一个组里，现场那条正是这种）。
//
// ⚠ 但进程组**收不到"自己另起了会话的后代"**：后代一旦 setsid()/setpgid()，就不在父的组里了
// —— 本仓库自己的 proc.Start 就是这么干的（applyNewSession：Setsid，为的是"妙手退出、服务还在"）。
// 所以超时的这一刀要做两件事，顺序不能反：
//
//  1. **先给后代拍快照**（按 ppid 走 /proc）—— 根一死，它的孩子会被 reparent 到 init（ppid=1），
//     那时再按 ppid 找就一条都找不回来了；
//  2. 再杀：先整组（kill(-pid)），再逐个补刀快照里那些"跑出组外"的后代。
//
// 这两条在 tree_test.go 里各有一条判据（普通孙进程 / setsid 逃逸者）。
type treeHandle struct{}

func prepareTree(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func attachTree(cmd *exec.Cmd) (treeHandle, error) { return treeHandle{}, nil }

func killTree(_ treeHandle, pid int) {
	if pid <= 0 {
		return
	}
	victims := descendantsOf(pid) // ① 先拍照（顺序见本文件顶部注释）
	// ② 组号 = 组长 pid（Setpgid 且 Pgid=0 ⇒ 子进程 pid）：常态后代一刀全收。
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	// ③ 组长自己（幂等：上面那刀通常已经带上它）。
	_ = syscall.Kill(pid, syscall.SIGKILL)
	// ④ 跑出组外/另起会话的后代：按快照逐个补刀。
	for _, victim := range victims {
		if victim != pid {
			_ = syscall.Kill(victim, syscall.SIGKILL)
		}
	}
}

func releaseTree(_ treeHandle) {}

// descendantsOf 列出 root 的所有后代（按 ppid 建树后 BFS）。取不到 /proc 就返回 nil
// （macOS 没有 /proc ⇒ 退化成"只杀进程组"，不报错、不影响命令本身的结论）。
func descendantsOf(root int) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := make(map[int][]int, len(entries))
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		if parent, ok := parentOf(pid); ok {
			children[parent] = append(children[parent], pid)
		}
	}
	var out []int
	queue := []int{root}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, child := range children[current] {
			out = append(out, child)
			queue = append(queue, child)
		}
	}
	return out
}

// parentOf 读 /proc/<pid>/stat 的第 4 个字段（ppid）。comm 里可能有空格/括号，
// 所以从最后一个 ")" 之后切（与 internal/winhost 的 posixCreated 同一手法）。
func parentOf(pid int) (int, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	text := string(raw)
	index := strings.LastIndex(text, ")")
	if index < 0 {
		return 0, false
	}
	fields := strings.Fields(text[index+1:])
	if len(fields) < 2 { // fields[0] = state，fields[1] = ppid
		return 0, false
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, false
	}
	return parent, true
}
