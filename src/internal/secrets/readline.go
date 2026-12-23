package secrets

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
)

// ── 两块交互原语（第十三批 · S3 轨 / §13.42）───────────────────────────────────
//
// 为什么这两块必须**先有原语、再有命令体**（教训 253「没有原语不许造命令体」）：
// `cli/main.py::ask` 的四段对话框（`_prompt_project_path` / `_ask_params` /
// `_confirm_scaffold` / `_ask_auto_deploy`）靠 `typer.prompt` 的 `EOFError` / `Abort`
// 区分三件**不同**的事：
//
//	① 用户**直接回车**        → 用默认值（继续问下一句）；
//	② 输入流**关了**（EOF）   → 取消建工程（立刻收场，**不再问**）；
//	③ **中断**（Ctrl-C/Abort）→ 同样立刻收场。
//
// Go 侧原来唯一那口读行（`internal/setupwizard` 的 `Prompt`，经 `Deps.SetupPrompt`
// 转进 `internal/cli`）把 EOF 折成**空串** ⇒ ②③ 与 ① **同形**。硬接的后果不是
// "体验差一点"，而是：`_scaffold_flow` 的 `while True` 会把 EOF 当成"再问一次"
// ⇒ 在**管道 / CI** 里**死循环**。所以这一层先把"读到空行"与"EOF"分成两档。
//
// # 分档（`LineKind`）—— 调用方必须能一条 `switch` 分清三件事
//
//	LineInput       读到一行。**空行也走这一档**（= 用户直接回车 ⇒ 用默认值）。
//	LineEOF         输入流结束（终端上的 Ctrl-D / 关掉的流）。**与空行分得开**。
//	LineInterrupted 读不下去（Ctrl-C / 流被外力关掉 / EIO…）：`Err` 里带原因。
//	LineNoTerminal  **没有交互终端**：一个字节都不读，响亮地报出来（绝不 hang）。
//
// # 非 TTY（管道 / CI）怎么处理（本轨的硬要求）
//
// 两条纪律，看的是**这一步要不要问到真人**（`Stream.Interactive`）：
//
//   - `Interactive=false`（读脚本喂进来的输入）：**照读**。管道 / 重定向的文件
//     是合法输入源（参考实现的 `input()` 也这么读），而"流关了"是**独立一档**
//     ⇒ 不存在"等一个永远不来的换行"这种静默 hang：流一关就交回 `LineEOF`。
//   - `Interactive=true`（这一步**必须**问到真人，`ask` 的四段对话框就是）：
//     `TTY=false` ⇒ **直接回 `LineNoTerminal`，一个字节都不读**。理由：赌
//     "管道里也许有数据"赌输的形状，正是在 CI 里挂住；脚本化输入有它自己的口
//     （`--yes` / `--project` / `--template`），**不靠**交互原语。
//
// # 与参考实现的一处有意差异
//
// `_ask_params` 的密值那一档写的是 `console.input(f"  {param.label}（输入不回显）> ")`
// —— Rich 的 `Console.input(password=…)` **默认 `password=False`**，也就是说参考实现
// **并没有真的关回显**，只是提示语这么写。`ReadSecretHidden` 按提示语的语义**真关**
// （POSIX termios / Windows `SetConsoleMode`），读完立刻恢复。

// LineKind 是一次读行的分档（见文件头）。
type LineKind int

const (
	// LineInput 读到一行 —— **空行也走这一档**（用户直接回车 ⇒ 调用方用默认值）。
	LineInput LineKind = iota
	// LineEOF 输入流结束 —— **与空行分得开**（调用方据此取消，不许再问）。
	LineEOF
	// LineInterrupted 读不下去（中断 / 流坏了）：`LineResult.Err` 里带原因。
	LineInterrupted
	// LineNoTerminal 没有交互终端（或压根没有输入流）：**一个字节都不读**。
	LineNoTerminal
)

// String 给人看的分档名（诊断 / 验收日志里点名用）。
func (k LineKind) String() string {
	switch k {
	case LineInput:
		return "LineInput"
	case LineEOF:
		return "LineEOF"
	case LineInterrupted:
		return "LineInterrupted"
	case LineNoTerminal:
		return "LineNoTerminal"
	}
	return "LineKind(?)"
}

// LineResult 一次读行的结果。
//
// `Text` 只在 `Kind == LineInput` 时有意义（**空串是合法值** = 用户直接回车）。
type LineResult struct {
	// Text 读到的那一行（已去掉行尾的换行；CRLF 也去掉 —— Python 的 `input()`
	// 在 universal newlines 下同样不带 `\r`）。
	Text string
	// Kind 分档（见 `LineKind`）。
	Kind LineKind
	// Err 出错 / 没有终端时的原因（`LineInput` / `LineEOF` 时为 nil）。
	Err error
}

// Stream 是一次交互读的输入面（**全部由调用方给**，本层不猜）。
type Stream struct {
	// In 输入流（生产 = `os.Stdin`）。`ReadSecretHidden` 要求它是 `*os.File`
	//（关回显要文件描述符）；`ReadLineEOF` 任何 `io.Reader` 都收。
	In io.Reader
	// Reader 是 `In` 之上**唯一**的那个缓冲读入器（调用方造一次、反复用）。
	//
	// ⚠ 为什么必须由调用方持有：对话框是**循环**问的，每次现造一个 `bufio.Reader`
	// 会把上一次预读进来的字节**丢掉** —— 那不是理论问题，是"用户输了两行、
	// 第二行凭空消失"。
	Reader *bufio.Reader
	// Out 提示语的落点（生产 = CLI 那条 stdout）。
	Out io.Writer
	// TTY `In` 是不是交互终端（由 `SystemStream` 探测后写进来）。
	TTY bool
	// Interactive 这一步是不是"**必须问到真人**"（`ask` 的四段对话框 = true；
	// 读脚本喂进来的输入 = false）。语义见文件头。
	Interactive bool
}

// NewReader 造一个"只读一次一行"的缓冲读入器（调用方持有一份、反复传给读原语）。
func NewReader(in io.Reader) *bufio.Reader {
	if reader, ok := in.(*bufio.Reader); ok {
		return reader
	}
	return bufio.NewReader(in)
}

// SystemStream 是生产输入面：`os.Stdin` + 调用方那条输出流 + 真终端判定。
//
// `out` 由调用方给（CLI 传它自己那条 stdout）—— 这样验收程序注入的缓冲能接住提示语，
// 不必去截真进程的 fd。
func SystemStream(out io.Writer) Stream {
	in := os.Stdin
	return Stream{
		In:          in,
		Reader:      NewReader(in),
		Out:         out,
		TTY:         isTerminalFile(in),
		Interactive: true,
	}
}

// ReadLineEOF 读一行，**把"读到空行"与"EOF"分成两档**（`LineKind`）。
//
// 提示语**先写后读**（与 `typer.prompt` 同序）；写不出去（`Out` 为 nil / 写失败）
// 不影响读 —— 提示只是给人看的，读的结果才是契约。
func ReadLineEOF(stream Stream, prompt string) LineResult {
	if stream.Reader == nil && stream.In == nil {
		return LineResult{Kind: LineNoTerminal,
			Err: errors.New("没有可读的输入流（`Stream.In` / `Stream.Reader` 都是空的）")}
	}
	if stream.Interactive && !stream.TTY {
		// 这一步要问到真人，而这里没有交互终端 ⇒ **一个字节都不读**（绝不 hang）。
		return LineResult{Kind: LineNoTerminal, Err: ErrNoTerminal}
	}
	writePrompt(stream.Out, prompt)
	return readOneLine(stream)
}

// ReadSecretHidden 读一行**且不回显**（模板密值参数 / 密码）。
//
// 非交互终端上**办不到**：没有终端就关不掉回显，读了就是把密值念到屏幕上
// ⇒ 那一档**一个字节都不读**，响亮回 `LineNoTerminal`（与 `remote secret set`
// 的交互档同一处纪律：**绝不用回显的提示顶替**）。
func ReadSecretHidden(stream Stream, prompt string) LineResult {
	if stream.In == nil && stream.Reader == nil {
		return LineResult{Kind: LineNoTerminal,
			Err: errors.New("没有可读的输入流（`Stream.In` / `Stream.Reader` 都是空的）")}
	}
	if !canHideEcho(stream) {
		return LineResult{Kind: LineNoTerminal, Err: ErrNoTerminal}
	}
	file := stream.In.(*os.File)
	writePrompt(stream.Out, prompt)
	restore, err := disableEcho(file)
	if err != nil {
		return LineResult{Kind: LineNoTerminal, Err: err}
	}
	// 读完**立刻**恢复（defer：连 panic 那条路也恢复；`restore` 自己幂等）。
	defer func() { _ = restore() }()
	return readOneLine(stream)
}

// ErrNoTerminal 是"没有交互终端"那一档的原因（文案面向用户，不再包一层）。
var ErrNoTerminal = errors.New(
	"没有交互终端（输入流不是 tty），读不到输入；非交互场景请用 `--yes` / 显式参数")

// canHideEcho 回答"这个输入面能不能**关掉回显**读一行"。
//
// 两个条件缺一不可：元数据说它是终端（`Stream.TTY`，由 `SystemStream` 探测后写进来）
// **且**真去问一次终端本身（`isTerminalFile`）—— 元数据说谎（测试里故意给过）时
// 以后者为准："关不掉回显就别读"这件事不许由调用方的声明决定。
func canHideEcho(stream Stream) bool {
	file, ok := stream.In.(*os.File)
	return ok && stream.TTY && isTerminalFile(file)
}

// readOneLine 是两块原语共用的"真读一行 + 分档"。
func readOneLine(stream Stream) LineResult {
	reader := stream.Reader
	if reader == nil {
		reader = NewReader(stream.In)
	}
	text, err := reader.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) {
			if text == "" {
				// **一个字节都没有** ⇒ 真正的 EOF（与"回车"分得开）。
				return LineResult{Kind: LineEOF}
			}
			// 末尾没有换行的最后一行：Python 的 `input()` 同样把它当一行交出来。
			return LineResult{Text: trimLineEnding(text), Kind: LineInput}
		}
		// 其它都按"读不下去"收场（中断 / 流被关掉 / EIO…）：错误本身留在 Err 里。
		return LineResult{Kind: LineInterrupted, Err: err}
	}
	return LineResult{Text: trimLineEnding(text), Kind: LineInput}
}

// trimLineEnding 去掉行尾的 `\n` 与 `\r`（Python 的 `input()` 不给行尾）。
func trimLineEnding(text string) string {
	text = strings.TrimSuffix(text, "\n")
	return strings.TrimSuffix(text, "\r")
}

// writePrompt 写提示语（写不出去不报错：提示只是给人看的）。
func writePrompt(out io.Writer, prompt string) {
	if out == nil || prompt == "" {
		return
	}
	_, _ = io.WriteString(out, prompt)
}
