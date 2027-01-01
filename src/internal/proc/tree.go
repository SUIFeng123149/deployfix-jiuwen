package proc

import (
	"os"
	"os/exec"
	"sync"
)

type treeKiller struct {
	mu     sync.Mutex
	armed  bool
	pid    int
	handle treeHandle
}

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
