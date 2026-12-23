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

// 本文件是**流式执行原语**（v0.56.58）：把"跑一条命令、逐行推给上层"这件事从
// `RunText`（一次性拿到全部输出）里分出来。
//
// # 为什么必须有它（一手证据）
//
// 2026-09-24 之前 `exec_command` 走 `RunText`：**命令跑完**才拿到输出、再按 `\n` 事后切行
// 补发 `log_line`。短命令看不出来，长任务就是灾难 —— 用户报的
// 「执行长下载或者拉取任务时，因为一直显示 exec_command 且完全没显示输出，只有运行中，
// 所以用户碰到长达 1 个小时的任务会存在误认为程序卡住的问题」正是这一条。
//
// 真机取样（会话 `s69fe71c9e7`）：`logs/039-cmd-run.err`（`docker pull`）写于 14:21:50、
// `logs/040-cmd-run.err`（`docker run … mvn clean package`，595,301 B）写于 14:50:09
// —— 中间 **28 分 19 秒零字节写入**，结束那一刻一次性落盘。
//
// # 三条实现口径（都是判据，改动要连带改 `stream_test.go`）
//
//  1. **OS 级合并**：`stdout` 与 `stderr` 指向**同一个**管道写端 —— 这就是 Python 的
//     `stderr=STDOUT`。于是"到达顺序"就是真实顺序（`RunText` 那条路是"先 stdout 再 stderr"，
//     交错顺序不保证，`docs/dev/go-architecture.md` §12.19 登记过这条有意差异）。
//  2. **行尾同时认 `\n` 与 `\r`**：`docker pull` / `npm i` / `mvn` 的进度条用 `\r` 原地刷新，
//     只认 `\n` 会让它们在整段跑完前**一行都不吐**（逐字节扫描里 `\r\n` 算**一次**换行）。
//  3. **输出仍然是全量的**：`Result.Stdout` = 合并后的**原始字节**解码（与 `RunText` 同一条
//     容错解码链）⇒ 落盘与工具输出一个字节都不少；`\r` 只影响**事件流**的切分。
//
// # 谁在用
//
// `internal/tools` 的 `gatedRunner`（`exec_command` 前台那条路）。**闸门仍然挂在工具层**
// （本包不认 `DEPLOYFIX_*`，与 `internal/webstatic` 同族的源码守卫口径）。
const (
	// streamChunk 单次读取的块大小（32 KiB：够大以摊薄系统调用，够小以让首行尽快出来）。
	streamChunk = 32 * 1024
	// streamLineCap 单行缓冲上限（1 MiB）：防"一条巨行"把内存吃光。**只影响事件流** ——
	// 超限时把已有内容当成一行推出去再续，`Result.Stdout` 不受影响（它走 raw 缓冲）。
	streamLineCap = 1 << 20
)

// StreamOptions 是 `RunStreaming` 的入参（在 `Options` 之上加"逐行回调"）。
type StreamOptions struct {
	Options
	// OnLine 每读到一行就回调一次（**同一个 goroutine 顺序调用**，不并发）。
	// 行尾认 `\n` 与 `\r`；**空行不回调**（进度条刷新会产生大量空片段，推给界面只是噪音）。
	// 可为 nil（那就只拿结果）。
	OnLine func(line string)
	// 收尾宽限用**嵌入的 Options.DrainGrace**（0 → 默认 1s）—— 与 RunText 的 WaitDelay 同一个
	// 字段、同一个理由（超时后 kill 的只是直接子进程，孙进程可能攥着管道写端），见那里的注释。

	// IdleTimeout 是**空闲看门狗**的阈值（v0.56.161）：连续这么久一个字节都没有，就砍掉整棵树
	// 并返回 ErrIdle。零值 = 关（老语义不变）。
	//
	// 为什么必须要它（一手证据，2026-10-28）：会话 `sbc66c7cd69` 里模型跑了一条
	// `node -e "while(true){}"`，从 10:29:12 到 10:46:07 **16 分 55 秒一个字节都没输出**，
	// 直到 `command_timeout_s` 的默认 1500s 到点才收场；那段时间 node.exe 烧了 678.9s CPU，
	// 用户在界面上看到的只有「运行中」。
	//
	// 计时从**启动**算（不是「第一行输出之后」）：卡在第一个字节之前的命令同样该收手。
	// 字节级而不是行级：进度条用 `\r` 原地刷新，字节在动就说明进程在干活。
	IdleTimeout time.Duration

	// Cancel 是**会话取消信号**（Web 停止按钮，v0.56.163）：通道关闭 ⇒ 立刻砍掉整棵树并返回
	// ErrCancelled。nil = 没挂（老语义不变）。
	//
	// 为什么挂这里而不在 tools 层轮询：进程句柄只在 `RunStreaming` 手里（`treePrepare` 接管了
	// `exec.CommandContext` 的 Cancel），tools 层拿不到 handle 就只能看着它跑完 —— 那正是
	// 2026-10-28 实测里「点了停止，命令还在跑」的样子。
	Cancel <-chan struct{}
}

// StreamResult 是流式运行的结局：`Result` + 事件流是否被"超长行"切过。
type StreamResult struct {
	Result
	// TruncatedLine 表示**事件流**里出现过被 `streamLineCap` 切开的超长行。
	// ⚠ 它不是"输出被截断"：`Result.Stdout` 始终是全量。
	TruncatedLine bool
	// DrainCut 表示**收尾时不再等管道 EOF**：子进程已经退出，但有别的进程还攥着它的
	// 输出写端（`cmd /c start`、`npm start &`、`docker compose` 的插件进程都是这种）。
	//
	// ⚠ 它不是「命令没跑完」：退出码、已经收到的输出都是真的；它只说明**可能还有尾部
	// 输出没收到**。调用方该把它当「结论有效、尾巴可能缺」告诉用户，而不是当成失败。
	DrainCut bool
}

// RunStreaming 跑一条命令，边跑边把行推给 `OnLine`，返回**全量**合并输出。
//
// 与 `RunText` 的差异只在"什么时候能看到输出"：退出码、超时语义（`ErrTimeout`）、
// `Check` 语义（`*CheckError`）、容错解码链、隐藏控制台、`Dir` / `Env` / `Input` 都一致。
// 是谁砍的这一局（v0.56.163）：空闲看门狗与停止按钮都要先取消 runCtx，光看「runCtx 被取消了」
// 已经分不清是哪一只手，所以各自在动手**之前**抢一次标记（CAS，先到先得）。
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

	// 空闲看门狗要能**单独**取消：超时归超时（ErrTimeout，ctx 自己到点），空闲归空闲
	// （ErrIdle）。真正的取消信号挂在子 context 上，两种死法才分得清（v0.56.161）。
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
		// 砍整棵树（v0.56.114，见 tree.go）：超时那一刻把孙进程一并收掉 ——
		// 只靠 DrainGrace 是"不再等它"，它还在跑。
		//
		// v0.56.161：空闲看门狗也走这条树杀。自旋的 `node.exe` 常常是 `sh -c` 的子进程，
		// 只杀直接子进程会把壳杀掉、真正烧 CPU 的那个留着继续跑。
		killer = treePrepare(cmd)
	}

	// 口径 ①：stdout 与 stderr 共用一个写端 ⇒ OS 级合并（`stderr=STDOUT`）。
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

	// 最近一次**收到字节**的时刻（UnixNano）。看门狗读、读线程写 —— 为一个时间戳去抢 raw 那把锁
	// 不值得，用 atomic。注意是**字节**级：进度条用 `\r` 原地刷新，字节在动就说明它还在干活。
	var lastByte atomic.Int64
	lastByte.Store(time.Now().UnixNano())
	// 这一局是谁砍的（v0.56.163）：看门狗与停止按钮动手前各抢一次 CAS，见上面那组常量。
	var fireReason atomic.Int32
	// 空闲看门狗（v0.56.161）：连续 `idle` 一个字节都没有 ⇒ 取消 runCtx。
	//
	// 为什么用"取消 context"而不是直接调 killer.kill()：`exec.CommandContext` 的 Cancel 已经被
	// treePrepare 接管，取消 runCtx 就是走同一条树杀路径 —— 一条路，不两套杀法。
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
	// 停止按钮（v0.56.163）：通道关闭 ⇒ 立刻砍整棵树。与看门狗走**同一条路**（取消 runCtx，
	// 而 runCtx 的 Cancel 已被 treePrepare 接管），不另起一套杀法；区别只在理由 —— 谁先抢到
	// fireReason 就是谁干的，上层据此说「你按了停止」而不是「它卡住了」。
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
			// v0.56.108（P2-⑱）：订阅者（`OnLine` → `events.emit`）**抛错不能打死读线程**，
			// 更不能打死整个进程。
			//
			// 参考实现这一层包的是 `suppress(Exception)`（`tools/builtin.py`，见
			// `docs/ops/tool-evidence.md` §5 表第 3 行），Go 侧一直没对位：`internal/events`
			// 明写"订阅者抛错向上传播"，而这个 `emit` 跑在 **goroutine** 里 ⇒ Python 那边
			// 只死一个读线程、会话还在，Go 这边是**整个进程 panic**。
			// 日志采集是取证的基础设施，它不该因为某个订阅者的 bug 而停摆。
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
				// 口径 ②：逐字节扫，`\n` 与 `\r` 都是行尾，`\r\n` 只算**一次**换行。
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
	killer.finish() // 先解除武装再释放句柄（见 tree.go 的口径 ③）
	// 看门狗与取消监听先停，再判它们有没有赢过这一局。
	//
	// 判据不是"自己记了个标志"（那要跨 goroutine 同步，而且"命令正常退出、看门狗在同一瞬
	// 决定开火"会变成假阳性），而是**谁取消的 runCtx**：父 ctx 到点 = 超时；父 ctx 没到点而
	// runCtx 已被取消 = 只有看门狗或停止按钮会这么干 —— 具体是谁，看动手前抢到的 fireReason
	// （v0.56.163：两个都会取消 runCtx，光看"被取消了"已经分不清了）。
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
	// 有超时的调用：无论超时还是正常退出，都**有界**地等读线程（见下面那段注释与
	// Options.DrainGrace）；无超时的调用无界等（管道已 EOF，读线程立刻回来 —— 不等会丢最后几行）。
	// 被空闲看门狗砍掉的那一局也必须有界：树杀之后仍可能有孙进程攥着写端。
	var truncated bool
	drainCut := false
	if ctx.Err() != nil || timed || idleFired || cancelFired {
		// 两段都必须有界，只是理由不同：
		//   · ctx.Err() != nil  → 超时。kill 的只是直接子进程，孙进程可能攥着写端（v0.56.114 的现场）。
		//   · timed && 正常退出 → **同一个病，同一个后果**：`cmd /c start …` 拉起 GUI 后自己立刻退出，
		//     GUI 继承写端 ⇒ EOF 永不到来。曾经这里是**无界**等读线程，于是 `exec_command` 在
		//     `cmd.Wait()` 返回之后又卡了三十多分钟（2026-10-24 六仓库实测，Go/Gin 那次），
		//     连 `command_timeout` 都救不了 —— 卡的已经不是 Wait。
		// 无超时的调用保持老语义（读到 EOF，金标冻着"输出一个字节不少"）：调用方没要求时限，
		// 这里就不该替它放弃尾部输出。
		grace := drainGrace(opts.DrainGrace)
		select {
		case truncated = <-pumped:
		case <-time.After(grace):
			// 读线程还在等 EOF：不再等它（它只写本地缓冲，不碰外部状态）。
			// 关掉读端是尽力而为 —— POSIX 上 close() 不保证打断阻塞中的 read()。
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
			Stderr:     "", // 口径 ①：合并了，没有单独的 stderr（同 Python 的 stderr=STDOUT）
			ReturnCode: code,
		},
		TruncatedLine: truncated,
		DrainCut:      drainCut,
	}

	if ctx.Err() == context.DeadlineExceeded {
		return result, fmt.Errorf("%w（%s）", ErrTimeout, opts.Timeout)
	}
	// 部分输出照样带回去："它卡住之前吐了什么"是判断卡在哪里的第一手证据。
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
