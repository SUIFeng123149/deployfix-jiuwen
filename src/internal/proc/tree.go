package proc

import (
	"os"
	"os/exec"
	"sync"
)

// 本文件是「超时那一刀要砍整棵树」的公共骨架（v0.56.114）。
//
// # 为什么（现场 se12c916940，2026-10-22）
//
// RunText 的超时只 kill **直接子进程**（exec.CommandContext 的默认行为），而真正在改宿主机
// 的是它 fork 出来的**孙进程**：本机 docker compose = docker.exe + 插件
// C:\Program Files\Docker\cli-plugins\docker-compose.exe（v5.4.0）。v0.56.113 让引擎
// 「不再等它」了（Options.DrainGrace + cmd.WaitDelay），但那个插件**仍在后台建容器、改端口**
// —— 引擎已经回去汇报「超时」，宿主机还在被改（一手旁证：那次「已超时」的 compose up 建出的
// 两个容器，比工具返回晚 9 秒才出现在日志里）。
//
// # 四条口径（改动要连带改 tree_test.go 与 acceptance/70）
//
//  1. **只给带超时的调用挂树**：无超时的调用语义是「一直跑到底」，不该顺手杀掉用户的后代
//     （exec_command 里「nohup server &」这类用法就是靠这个活下来的）。
//  2. **接管 ctx 取消那一刻的动作**（cmd.Cancel），而不是另起看门狗：exec 默认在 ctx 结束
//     时**先杀根**，根一死它的孩子就被 reparent 到 init（ppid=1），按 ppid 找后代的快照就
//     一条也捞不回来 —— 跑出进程组的孩子（setsid 过的，比如本仓库 proc.Start 起的服务）
//     恰恰只能靠快照收。实测：acceptance/70 的 ①.1 与 ①.4 同形判据曾一条红一条绿，
//     就是"谁先动手"的竞态。
//  3. **只杀一次**，且 Wait() 一回来就 finish() —— POSIX 的 kill(-pgid) 认的是**组号**：
//     子进程被回收后组号可能被复用，晚杀会误伤别人。Windows 侧是句柄（job object），没有
//     这个复用问题，但同样只杀一次、正常结束**不**杀（KILL_ON_JOB_CLOSE 有意不设：那会让
//     「命令正常退出、后代继续跑」的老语义变成「后代一起死」）。
//  4. 绑不上平台句柄 / 取不到进程表时**退化成老行为**（只砍直接子进程），绝不因此让整条
//     命令报错 —— 收尾是尽力而为，命令本身的结论才是判据。
//
// 平台差异收在 tree_posix.go / tree_windows.go：POSIX 用**进程组 + 后代快照**，Windows 用
// **Job Object**（TerminateJobObject）。
type treeKiller struct {
	mu     sync.Mutex
	armed  bool
	pid    int
	handle treeHandle
}

// treePrepare 在 cmd.Start() **之前**调用：平台预置（POSIX 建进程组）+ 接管 Cancel。
func treePrepare(cmd *exec.Cmd) *treeKiller {
	killer := &treeKiller{armed: true}
	prepareTree(cmd)
	cmd.Cancel = func() error {
		if killer.kill() {
			// 返回 nil = 「我已经把它收掉了」：exec 会把 ctx.Err()（DeadlineExceeded）记成
			// Wait 的错误，调用方本来也是按 ctx.Err() 判超时的（RunText 先看这一条）。
			return nil
		}
		return os.ErrProcessDone
	}
	return killer
}

// attach 在 cmd.Start() **之后**调用：记下 pid、绑平台句柄（Windows 的 job object）。
func (k *treeKiller) attach(cmd *exec.Cmd) {
	k.mu.Lock()
	k.pid = cmd.Process.Pid
	k.mu.Unlock()
	handle, err := attachTree(cmd)
	if err != nil {
		// 绑不上：POSIX 照样能按 pid 杀进程组与后代；Windows 由 killTree 退回 TerminateProcess。
		return
	}
	k.mu.Lock()
	k.handle = handle
	k.mu.Unlock()
}

// kill 砍整棵树；返回是否真的动了手（**只动一次**）。
func (k *treeKiller) kill() bool {
	if k == nil {
		return false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.armed || k.pid <= 0 {
		return false
	}
	k.armed = false
	killTree(k.handle, k.pid)
	return true
}

// finish 在 Wait() 返回后调用：**先解除武装**（免得随后的 cancel() 去杀一个已经回收的组号），
// 再释放平台句柄。
func (k *treeKiller) finish() {
	if k == nil {
		return
	}
	k.mu.Lock()
	k.armed = false
	handle := k.handle
	k.handle = treeHandle{}
	k.mu.Unlock()
	releaseTree(handle)
}
