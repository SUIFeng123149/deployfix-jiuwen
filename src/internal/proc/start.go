package proc

import (
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
)

// Child 是一次**后台启动**的句柄（Python `subprocess.Popen` 的最小等价物）。
//
// 为什么放在 `internal/proc`：本包是**子进程的唯一入口**（`exec_guard_test.go` 扫描全树，
// 其它包不许裸 `exec.Command`）。「已部署项目的本地启停」（`internal/deployed`）要真的把
// 服务起起来，就必须经过这里。
type Child struct {
	pid  int
	done chan struct{}
	once sync.Once

	mu   sync.Mutex
	code int
}

// PID 是子进程的 pid（登记表里记的就是它）。
func (c *Child) PID() int { return c.pid }

// Poll 返回 `(退出码, 是否已退出)` —— 对应 Python 的 `proc.poll()`（None = 还活着）。
//
// 与 Python 一致：**poll 顺手回收子进程**（POSIX 僵尸只看 `kill(pid, 0)` 会被当成活人，
// v0.56.47 的"秒死"探测就是为这个）。
func (c *Child) Poll() (int, bool) {
	select {
	case <-c.done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.code, true
	default:
		return 0, false
	}
}

// Wait 阻塞到子进程退出，返回退出码。
func (c *Child) Wait() int {
	<-c.done
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.code
}

// Start 在**后台**起一个进程，把 stdout/stderr 都重定向到 `out`（Python 的
// `Popen(..., stdout=fh, stderr=STDOUT, start_new_session=True, close_fds=True, **hidden_kwargs())`）。
//
// `applyNewSession` 在 POSIX 上给 `Setsid`（新会话 —— 妙手退出后服务继续跑，这正是
// 「目录删不掉」的由来），在原生 Windows 上等价于 Python 的**忽略**（Windows 没有会话概念）。
// 隐藏控制台窗口沿用本包默认（`CREATE_NO_WINDOW`），与 `RunText` 同一口径。
func Start(args []string, opts Options, out io.Writer) (*Child, error) {
	if len(args) == 0 {
		return nil, errors.New("Start: args 不能为空")
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = opts.Dir
	if opts.Env != nil {
		cmd.Env = opts.Env
	}
	applyHiddenWindow(cmd, !opts.ShowWindow)
	applyNewSession(cmd)
	if out != nil {
		cmd.Stdout = out
		cmd.Stderr = out
	}
	if opts.InputReader != nil {
		cmd.Stdin = opts.InputReader
	} else if opts.Input != "" {
		cmd.Stdin = strings.NewReader(opts.Input)
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	child := &Child{pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				code = -1
			}
		}
		child.mu.Lock()
		child.code = code
		child.mu.Unlock()
		child.once.Do(func() { close(child.done) })
	}()
	return child, nil
}
