package proc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

const CreateNoWindow = 0x08000000

// FallbackEncodings 是解码时依次尝试的编码（与 Python 侧同名列表逐字一致，顺序即契约）。
var FallbackEncodings = []string{"utf-8", "gbk", "cp936", "big5"}

// ErrTimeout 表示子进程超时（Python 侧对应 `subprocess.TimeoutExpired`）。
var ErrTimeout = errors.New("子进程超时")

var ErrIdle = errors.New("子进程连续没有输出")

var ErrCancelled = errors.New("子进程被取消")

// CheckError 对应 Python 的 `subprocess.CalledProcessError`（`Check: true` 且非零退出时返回）。
type CheckError struct {
	Args       []string
	ReturnCode int
	Stdout     string
	Stderr     string
}

func (e *CheckError) Error() string {
	return fmt.Sprintf("命令返回非零退出码 %d: %s", e.ReturnCode, strings.Join(e.Args, " "))
}

// Result 是一次运行的解码后结果。
type Result struct {
	Args       []string
	ReturnCode int
	Stdout     string
	Stderr     string
}

// Options 是 RunText 的可选参数（零值即"最常用的默认"）。
type Options struct {
	Timeout    time.Duration // 0 = 不超时（Python 默认 None）
	Dir        string        // 工作目录
	Env        []string      // 完整环境（nil = 继承）
	Check      bool          // 非零退出是否返回 *CheckError
	Input      string        // 以 UTF-8 写入子进程 stdin
	ShowWindow bool

	InputReader io.Reader

	DrainGrace time.Duration
}

const defaultDrainGrace = time.Second

func drainGrace(d time.Duration) time.Duration {
	if d <= 0 {
		return defaultDrainGrace
	}
	return d
}

func DecodeOutput(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	if text, ok := decodeStrict(raw, gbkEncoding()); ok {
		return text
	}
	if text, ok := decodeStrict(raw, big5Encoding()); ok {
		return text
	}
	return replaceInvalidUTF8(string(raw))
}

// decodeStrict 用给定编码解码；出现替换字符或报错即视为"这种编码不成立"。
func decodeStrict(raw []byte, enc decoder) (string, bool) {
	if enc == nil {
		return "", false
	}
	text, err := enc.decode(raw)
	if err != nil {
		return "", false
	}
	if strings.ContainsRune(text, utf8.RuneError) {
		return "", false
	}
	return text, true
}

// replaceInvalidUTF8 按"每个非法字节一个 U+FFFD"替换（Python `decode(errors="replace")` 的粒度）。
func replaceInvalidUTF8(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && size <= 1 {
			b.WriteRune(utf8.RuneError)
			s = s[1:]
			continue
		}
		b.WriteString(s[:size])
		s = s[size:]
	}
	return b.String()
}

func DecodeUTF8Replace(raw []byte) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	return replaceInvalidUTF8(string(raw))
}

func RunText(args []string, opts Options) (*Result, error) {
	if len(args) == 0 {
		return nil, errors.New("RunText: args 不能为空")
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	} else {
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = opts.Dir
	if opts.Env != nil {
		cmd.Env = opts.Env
	}
	applyHiddenWindow(cmd, !opts.ShowWindow)
	timed := opts.Timeout > 0
	var killer *treeKiller
	if timed {
		cmd.WaitDelay = drainGrace(opts.DrainGrace)
		killer = treePrepare(cmd)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if opts.InputReader != nil {
		cmd.Stdin = opts.InputReader
	} else if opts.Input != "" {
		cmd.Stdin = strings.NewReader(opts.Input) // Python 侧是 input_text.encode("utf-8")
	}

	if err := cmd.Start(); err != nil {
		return &Result{Args: append([]string{}, args...), ReturnCode: -1}, err
	}
	if timed {
		killer.attach(cmd) // 绑平台句柄（Windows 的 job object）；POSIX 只需 pid
	}
	runErr := cmd.Wait()
	killer.finish()
	result := &Result{
		Args:       append([]string{}, args...),
		Stdout:     DecodeOutput(stdout.Bytes()),
		Stderr:     DecodeOutput(stderr.Bytes()),
		ReturnCode: cmd.ProcessState.ExitCode(),
	}

	if ctx.Err() == context.DeadlineExceeded {
		return result, fmt.Errorf("%w（%s）", ErrTimeout, opts.Timeout)
	}
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr = nil
	}
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			result.ReturnCode = exitErr.ExitCode()
			if opts.Check {
				return result, &CheckError{
					Args: result.Args, ReturnCode: result.ReturnCode,
					Stdout: result.Stdout, Stderr: result.Stderr,
				}
			}
			return result, nil // 与 Python 一致：不 check 就不算错误，调用方自己看 returncode
		}
		return result, runErr // 起不来（ENOENT 等）
	}
	return result, nil
}

func CommandContext(ctx context.Context, args []string, opts Options) (*exec.Cmd, error) {
	if len(args) == 0 {
		return nil, errors.New("CommandContext: args 不能为空")
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = opts.Dir
	if opts.Env != nil {
		cmd.Env = opts.Env
	}
	applyHiddenWindow(cmd, !opts.ShowWindow)
	return cmd, nil
}

// RunTextSimple 是最常用的形态（无超时、继承环境、不 check）。
func RunTextSimple(args ...string) (*Result, error) {
	return RunText(args, Options{})
}

// Output 便于调用方只关心"抓到的那段文本"（自检/指纹那种用途）：
// 返回 stdout 的已解码文本，出错时返回 stderr（已解码）+ 错误。
func Output(args ...string) (string, error) {
	res, err := RunText(args, Options{})
	if err != nil {
		return res.Stderr, err
	}
	return res.Stdout, nil
}

func EnvironWith(overrides map[string]string) []string {
	env := os.Environ()
	for key, value := range overrides {
		prefix := key + "="
		replaced := false
		for i, item := range env {
			if strings.HasPrefix(item, prefix) {
				env[i] = prefix + value
				replaced = true
				break
			}
		}
		if !replaced {
			env = append(env, prefix+value)
		}
	}
	return env
}
