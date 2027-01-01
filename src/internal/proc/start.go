package proc

import (
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
)

type Child struct {
	pid  int
	done chan struct{}
	once sync.Once

	mu   sync.Mutex
	code int
}

func (c *Child) PID() int { return c.pid }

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
		if !retryStartBreakaway(cmd) {
			return nil, err
		}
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
