package proc

import (
	"bufio"
	"errors"
	"io"
	"os/exec"
	"sync"
)

// Pipe 是一次**双向管道**子进程的句柄（`stdin`/`stdout` 都是管道）。
//
// 为什么需要它：`Start` 只能把 stdout 重定向到一个 `io.Writer`、把 stdin 一次性喂进去，
// 而**协议通道**（`ssh host '<root>/engine agent --stdio'`）要在管道上**来回**说话：
// 写一帧请求、读一帧响应，还要能读事件与审批。这是本项目里唯一需要"交互式子进程"的地方。
//
// 文本语义与 Python 的 `_spawn_ssh` 对齐：**UTF-8 解码 + `errors="replace"`**
// （远端 agent 的输出若含非 UTF-8 字节，不能让客户端崩），并且**只读 stdout、丢弃 stderr**
// （`stderr=DEVNULL`）—— 否则 ssh 的警告会混进协议帧里。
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

// Open 起一个**交互式**子进程：stdin/stdout 都是管道，stderr 丢弃。
//
// 与 `Start` 的两处有意不同（都照 Python 的 `_spawn_ssh`）：**不** `Setsid`
// （通道是前台子进程，跟着妙手一起生灭），也**不**支持 `opts.Input`（stdin 是管道，不是一次性输入）。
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

// Reader 读端（协议帧按行读；**已经过 UTF-8 replace 解码**）。
func (p *Pipe) Reader() *bufio.Reader { return p.reader }

// Writer 写端（写一帧后由调用方决定是否 flush —— `protocol.WriteMessage` 自带 flush）。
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

// Close 关 stdin 并等子进程退出（超时后由调用方决定要不要 Kill）。
//
// 与 Python 的 `AgentChannel.close()` 同口径：关不掉就**硬杀**，别卡住 UI。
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

// utf8ReplaceReader 复刻 Python 文本流的 `encoding="utf-8", errors="replace"`：
// 逐个**非法字节**换成 U+FFFD（与 Go 的 `strings.ToValidUTF8` 不同 —— 后者把一整段
// 非法字节只换一个替换符，两侧在"远端输出含乱码"时会读出不同的帧）。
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
