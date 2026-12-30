// Package proc 是**子进程的唯一入口**（行为等价迁移自 src/deployfix/proc.py）。
//
// 为什么要有它（v0.11.1 的真实故障 + v0.39.0 的真机现场）：
//
//  1. **绝不因解码失败而抛异常**：中文 Windows 下 `powershell.exe`/`cmd.exe` 的输出是 **GBK**，
//     按 locale（WSL 里是 UTF-8）严格解码会 `UnicodeDecodeError`，把 Web 请求打成 500。
//     解码顺序：UTF-8 → GBK → CP936 → Big5 → locale → 强制替换（对应 Python 的 `_FALLBACK_ENCODINGS`）。
//  2. **不给控制台子进程开窗口**：窗口版客户端自己没有控制台，每跑一次 `tasklist`/`netstat`/`sc`/
//     `powershell`（而且都在轮询里），Windows 就给子进程**新建一个控制台窗口** → 用户看到"终端一直闪"。
//     所以本包在原生 Windows 上默认带 `CREATE_NO_WINDOW`。
//
// 纪律（对应 Python 侧的两条源码守卫）：
//   - **其它包不许直接 `os/exec`** —— `exec_guard_test.go` 会扫描并让违规文件红（要例外就写
//     `//proc-allow-exec: 理由`）；
//   - 需要"看得懂的中文"的地方都用本包，不要自己在别处 `text=True`/`String()` 硬解。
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

// CreateNoWindow 是 Windows 的 `CREATE_NO_WINDOW`（0x08000000）—— 值不能写错，有测试钉着。
const CreateNoWindow = 0x08000000

// FallbackEncodings 是解码时依次尝试的编码（与 Python 侧同名列表逐字一致，顺序即契约）。
var FallbackEncodings = []string{"utf-8", "gbk", "cp936", "big5"}

// ErrTimeout 表示子进程超时（Python 侧对应 `subprocess.TimeoutExpired`）。
var ErrTimeout = errors.New("子进程超时")

// ErrIdle 表示子进程**连续一段时间一个字节都没输出**，被空闲看门狗砍掉了（v0.56.161）。
//
// 与 ErrTimeout 分开的理由：两者都会杀进程，但要说的话完全不同 —— 超时是「你给的时限到了」，
// 空闲是「它一声不响，像卡住了」。混成一句会让模型照着「调大 timeout_s」去改，而真正该做的
// 是加 `background=true` 或者让它有点输出（见 `internal/tools/exec.go` 那段文案）。
var ErrIdle = errors.New("子进程连续没有输出")

// ErrCancelled 表示子进程被**用户主动叫停**（Web 停止按钮，v0.56.163）。
//
// 又一次分开的理由：三种死法要说的话不一样 —— 超时是「你给的时限到了」、空闲是「它一声不响像
// 卡住了」、取消是「你按了停止」。混成一句，模型/user 会照着错的证据去改（调时限、加输出），
// 而这次它根本不该再做什么：会话已经停了。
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
	ShowWindow bool          // true = 原生 Windows 上**不**隐藏窗口（默认 false = 隐藏）

	// InputReader 用**流式**方式喂 stdin（SSH 审计 D16，v0.56.181）：
	//
	// 为什么加它：推 15–25MB 的分发包时，Input 那一档要把整包**读进内存再变成字符串**
	// （多一份副本、峰值内存翻倍）。这里直接把文件句柄接给子进程 —— 内核在两边之间搬字节，
	// 进程内存占用与包大小无关。
	//
	// 优先级：InputReader 非 nil 时用它，否则才看 Input（**老调用点一个字节都不变**）。
	InputReader io.Reader

	// DrainGrace 是**收尾有界**的那段宽限（0 → 默认 1s）。
	//
	// 生效处：`Timeout > 0` 时交给 `exec.Cmd.WaitDelay`（见 RunText）；
	// `RunStreaming` 在超时那条路上也用它（等读线程，见 stream.go）。
	//
	// 为什么必须有界（2026-10-22 现场 `se12c916940`，go-lessons #281 的另一条路）：
	// `exec.CommandContext` 超时只 kill **直接子进程**；而 `cmd.Stdout` 接的是
	// `bytes.Buffer` ⇒ `exec` 内部起了一个拷贝 goroutine，`Wait()` 要等它读到 EOF。
	// 孙进程攥着同一个写端时 EOF 要等它自己退出：本机 `docker compose` = `docker.exe` +
	// 插件 `C:\Program Files\Docker\cli-plugins\docker-compose.exe`（v5.4.0）⇒ 给了 300s 的
	// `compose up` **878s 才回来**（差的那 9 分半全卡在这一层）；那段时间插件的 compose
	// 还在改宿主机 —— 证据：工具"已超时"返回 9 秒后，它建出的两个容器才出现在日志里。
	DrainGrace time.Duration
}

// defaultDrainGrace 是 DrainGrace 的零值含义（Python 参考实现 `reader.join(5)` 的同族；
// 这里取 1s：超时本来就意味着"不体面地结束"，多等 1s 够把已写进管道的字节收干净）。
const defaultDrainGrace = time.Second

// drainGrace 把零值折成默认宽限（**别在别处再写一遍这个 if**，两处口径要一起变）。
func drainGrace(d time.Duration) time.Duration {
	if d <= 0 {
		return defaultDrainGrace
	}
	return d
}

// DecodeOutput 把子进程原始输出解码成文本，**永不 panic、永不报错**。
//
// 顺序与 Python 的 `decode_output` 一致：UTF-8 → GBK → CP936 → Big5 → locale（UTF-8）强制替换。
// "严格"的判定：该编码能解出**没有替换字符**的结果才算成功（x/text 的 GBK/Big5 解码器对非法字节
// 会吐 U+FFFD 而不是报错，所以不能只看 error）。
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
	// 兜底：按 locale（本实现固定 UTF-8）逐字节替换 —— 与 Python `errors="replace"` 的粒度一致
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

// DecodeUTF8Replace 复刻 `text.decode("utf-8", errors="replace")`：非法字节**逐字节**变 U+FFFD。
//
// 与 `DecodeOutput` 的区别：那个是"容错解码链"（UTF-8 → GBK → Big5，读子进程输出用），
// 而会话回放（`transcript.jsonl` 的 `read_text(encoding="utf-8", errors="replace")`）**只认
// UTF-8**、坏字节如实显示成替换字符 —— 两者在坏字节上的结论不同，不能互相顶替。
func DecodeUTF8Replace(raw []byte) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	return replaceInvalidUTF8(string(raw))
}

// RunText 是 `exec.Command` 的容错版：stdout/stderr 一律是**已解码**的 str（GBK 也能读懂）。
//
// 默认不隐藏窗口以外的平台差异：`ShowWindow=false`（默认）在原生 Windows 上带 `CREATE_NO_WINDOW`，
// 其它平台不带（`SysProcAttr` 是平台专属字段，见 sysproc_*.go）。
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
		// **收尾有界**（见 Options.DrainGrace）：超时后 Wait 至多再等这段宽限就关掉管道，
		// 而不是等到孙进程自己退出。无超时的调用保持老语义（读到 EOF）—— 那是金标冻着的
		// "输出一个字节不少"，只有"超时"这条路本来就该放弃尾部输出。
		cmd.WaitDelay = drainGrace(opts.DrainGrace)
		// **砍整棵树**（v0.56.114，见 tree.go）：WaitDelay 只是"不再等"，而被 kill 的直接
		// 子进程拉起的孙进程（docker compose 插件）仍在改宿主机 —— 超时那一刻把它连带收掉。
		// 接管的是 cmd.Cancel：**先拍后代快照、再杀**，顺序反了就跑出进程组的后代就收不到。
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
		// 起不来（ENOENT 等）：与改动前同形 —— 给一个可读的 Result（Output 会取它的
		// Stderr），退出码 -1，错误原样上抛。
		return &Result{Args: append([]string{}, args...), ReturnCode: -1}, err
	}
	if timed {
		killer.attach(cmd) // 绑平台句柄（Windows 的 job object）；POSIX 只需 pid
	}
	runErr := cmd.Wait()
	killer.finish() // 先解除武装再释放句柄（见 tree.go 的口径 ③）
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
		// 子进程**自己**正常退出，只是有后代还攥着管道 —— 那正是"收尾有界"要放弃的那段
		// （WaitDelay 只在"进程已成功退出"时才回这个错；非零退出走的是 *ExitError）。
		// 退出码是 0 就不能把一次成功的命令报成失败：调用方只认退出码，报错会让
		// verify_probe 那类地方把"部署好了"说成"工具执行异常"。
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

// CommandContext 构造一个带有本包统一平台设置的 *exec.Cmd。
//
// 需要自己接管 stdout/stderr、Cancel 或 WaitDelay 的调用方（例如长期运行的
// openJiuwen 桥与交互式客户端重入）仍应经过本包：目录、环境和隐藏控制台窗口
// 只在这里设置一次，避免各调用点各写一套。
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

// EnvironWith 返回"当前进程环境 + 覆盖项"（Python 侧用 `{**os.environ, ...}`）。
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
