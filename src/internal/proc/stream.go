package proc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// streamChunk 单次读取的块大小（32 KiB：够大以摊薄系统调用，够小以让首行尽快出来）。
	streamChunk   = 32 * 1024
	streamLineCap = 1 << 20
)

// StreamOptions 是 `RunStreaming` 的入参（在 `Options` 之上加"逐行回调"）。
type StreamOptions struct {
	Options
	OnLine func(line string)

	IdleTimeout time.Duration

	Cancel <-chan struct{}
}

// StreamResult 是流式运行的结局：`Result` + 事件流是否被"超长行"切过。
type StreamResult struct {
	Result
	TruncatedLine bool
	DrainCut      bool
}

const (
	fireReasonNone int32 = iota
	fireReasonIdle
	fireReasonCancel
)

func RunStreaming(args []string, opts StreamOptions) (*StreamResult, error) {
	if len(args) == 0 {
		return nil, errors.New("RunStreaming: args 不能为空")
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	cmd := exec.CommandContext(runCtx, args[0], args[1:]...)
	cmd.Dir = opts.Dir
	if opts.Env != nil {
		cmd.Env = opts.Env
	}
	applyHiddenWindow(cmd, !opts.ShowWindow)
	timed := opts.Timeout > 0
	idle := opts.IdleTimeout
	cancelSignal := opts.Cancel
	var killer *treeKiller
	if timed || idle > 0 || cancelSignal != nil {
		killer = treePrepare(cmd)
	}

	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = writer
	cmd.Stderr = writer
	if opts.InputReader != nil {
		cmd.Stdin = opts.InputReader
	} else if opts.Input != "" {
		cmd.Stdin = strings.NewReader(opts.Input)
	}
	if err := cmd.Start(); err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return nil, err
	}
	// 父进程必须关掉写端：否则读端永远等不到 EOF（子进程继承的那一份由它自己关）。
	_ = writer.Close()
	if timed || idle > 0 || cancelSignal != nil {
		killer.attach(cmd)
	}

	var lastByte atomic.Int64
	lastByte.Store(time.Now().UnixNano())
	var fireReason atomic.Int32
	var stopWatch func()
	if idle > 0 {
		watchCtx, watchCancel := context.WithCancel(ctx)
		stopWatch = watchCancel
		go func() {
			// 检查频率：阈值的四分之一，夹在 50ms ~ 1s（阈值 180s 时就是每 1s 看一眼，别空转）。
			tick := idle / 4
			if tick < 50*time.Millisecond {
				tick = 50 * time.Millisecond
			}
			if tick > time.Second {
				tick = time.Second
			}
			ticker := time.NewTicker(tick)
			defer ticker.Stop()
			for {
				select {
				case <-watchCtx.Done():
					return
				case <-ticker.C:
					if time.Since(time.Unix(0, lastByte.Load())) < idle {
						continue
					}
					fireReason.CompareAndSwap(fireReasonNone, fireReasonIdle)
					cancelRun()
					return
				}
			}
		}()
	}
	var stopCancel func()
	if cancelSignal != nil {
		watchCtx, watchCancel := context.WithCancel(ctx)
		stopCancel = watchCancel
		go func() {
			select {
			case <-watchCtx.Done():
			case <-cancelSignal:
				fireReason.CompareAndSwap(fireReasonNone, fireReasonCancel)
				cancelRun()
			}
		}()
	}

	var (
		mu  sync.Mutex
		raw bytes.Buffer
	)
	// 读线程把"事件流里切过超长行"这个事实带回主线程（用 channel，不用共享变量）。
	pumped := make(chan bool, 1)
	go func() {
		defer func() { _ = reader.Close() }()
		truncated := false
		chunk := make([]byte, streamChunk)
		pending := make([]byte, 0, 4096)
		skipLF := false
		emit := func() {
			if len(pending) == 0 {
				return
			}
			line := DecodeOutput(pending)
			pending = pending[:0]
			if strings.TrimSpace(line) == "" || opts.OnLine == nil {
				return
			}
			func() {
				defer func() { _ = recover() }()
				opts.OnLine(line)
			}()
		}
		for {
			n, readErr := reader.Read(chunk)
			if n > 0 {
				lastByte.Store(time.Now().UnixNano())
				mu.Lock()
				raw.Write(chunk[:n])
				mu.Unlock()
				for _, b := range chunk[:n] {
					if b == '\n' || b == '\r' {
						if skipLF && b == '\n' {
							skipLF = false
							continue
						}
						skipLF = b == '\r'
						emit()
						continue
					}
					skipLF = false
					pending = append(pending, b)
					if len(pending) >= streamLineCap {
						truncated = true
						emit()
					}
				}
			}
			if readErr != nil {
				break // EOF（正常结束）或读错误（进程被杀）
			}
		}
		emit() // 最后一行可能没有换行结尾
		pumped <- truncated
	}()

	waitErr := cmd.Wait()
	killer.finish()
	if stopWatch != nil {
		stopWatch()
	}
	if stopCancel != nil {
		stopCancel()
	}
	fired := fireReasonNone
	if runCtx.Err() != nil && ctx.Err() == nil {
		fired = fireReason.Load()
	}
	idleFired := idle > 0 && fired == fireReasonIdle
	cancelFired := fired == fireReasonCancel
	var truncated bool
	drainCut := false
	if ctx.Err() != nil || timed || idleFired || cancelFired {
		grace := drainGrace(opts.DrainGrace)
		select {
		case truncated = <-pumped:
		case <-time.After(grace):
			drainCut = true
			_ = reader.Close()
		}
	} else {
		truncated = <-pumped
	}

	code := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	mu.Lock()
	text := DecodeOutput(raw.Bytes())
	mu.Unlock()
	result := &StreamResult{
		Result: Result{
			Args:       append([]string{}, args...),
			Stdout:     text,
			Stderr:     "",
			ReturnCode: code,
		},
		TruncatedLine: truncated,
		DrainCut:      drainCut,
	}

	if ctx.Err() == context.DeadlineExceeded {
		return result, fmt.Errorf("%w（%s）", ErrTimeout, opts.Timeout)
	}
	if idleFired {
		return result, fmt.Errorf("%w（连续 %s 没有任何输出）", ErrIdle, idle)
	}
	// 取消排在超时之后、空闲之前判定：父 ctx 到点是超时（上面已经返回），与用户按停止无关；
	// 而「空闲」和「取消」同时成立时，用户按下去的那一下才是真相。
	if cancelFired {
		return result, fmt.Errorf("%w（用户按了停止）", ErrCancelled)
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			result.ReturnCode = exitErr.ExitCode()
			if opts.Check {
				return result, &CheckError{
					Args: result.Args, ReturnCode: result.ReturnCode,
					Stdout: result.Stdout, Stderr: result.Stderr,
				}
			}
			return result, nil // 与 Python 一致：不 check 就不算错误
		}
		return result, waitErr // 起不来（ENOENT 等）
	}
	return result, nil
}
