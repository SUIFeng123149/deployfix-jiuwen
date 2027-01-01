package proc

import (
	"bufio"
	"errors"
	"io"
	"os/exec"
	"sync"
)

type Pipe struct {
	cmd    *exec.Cmd
	reader *bufio.Reader

	stdin   io.WriteCloser
	mu      sync.Mutex
	closed  bool
	done    chan struct{}
	code    int
	waitErr error
}

func Open(args []string, opts Options) (*Pipe, error) {
	if len(args) == 0 {
		return nil, errors.New("Open: args 不能为空")
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = opts.Dir
	if opts.Env != nil {
		cmd.Env = opts.Env
	}
	applyHiddenWindow(cmd, !opts.ShowWindow)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = nil // = /dev/null（Python 的 stderr=DEVNULL）
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pipe := &Pipe{cmd: cmd, stdin: stdin, done: make(chan struct{})}
	pipe.reader = bufio.NewReader(&utf8ReplaceReader{source: stdout})
	go func() {
		err := cmd.Wait()
		pipe.mu.Lock()
		pipe.waitErr = err
		pipe.code = exitCode(err)
		pipe.mu.Unlock()
		close(pipe.done)
	}()
	return pipe, nil
}

// PID 子进程的 pid。
func (p *Pipe) PID() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *Pipe) Reader() *bufio.Reader { return p.reader }

func (p *Pipe) Writer() io.Writer { return p.stdin }

// CloseStdin 关掉写端（协议里就是"我说完了"）。
func (p *Pipe) CloseStdin() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	return p.stdin.Close()
}

// Wait 阻塞到子进程退出，返回退出码。
func (p *Pipe) Wait() int {
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.code
}

func (p *Pipe) Close() int {
	_ = p.CloseStdin()
	return p.Wait()
}

// Kill 硬杀子进程（`close()` 里那条"关不掉就杀"的兜底）。
func (p *Pipe) Kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	if err := p.cmd.Process.Kill(); err != nil {
		return err
	}
	return nil
}

// exitCode 把 `cmd.Wait()` 的错误折成退出码（-1 = 说不清）。
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

type utf8ReplaceReader struct {
	source io.Reader
	buffer []byte
}

func (r *utf8ReplaceReader) Read(target []byte) (int, error) {
	for len(r.buffer) == 0 {
		chunk := make([]byte, 4096)
		read, err := r.source.Read(chunk)
		if read > 0 {
			// 复用本包已有的 `replaceInvalidUTF8`（每个非法字节一个 U+FFFD，
			// 与 Python 的 `decode(errors="replace")` 粒度一致）
			r.buffer = []byte(replaceInvalidUTF8(string(chunk[:read])))
		}
		if err != nil {
			if len(r.buffer) == 0 {
				return 0, err
			}
			break
		}
	}
	copied := copy(target, r.buffer)
	r.buffer = r.buffer[copied:]
	return copied, nil
}
