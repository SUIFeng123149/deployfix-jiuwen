package secrets

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
)

// LineKind 是一次读行的分档（见文件头）。
type LineKind int

const (
	LineInput LineKind = iota
	LineEOF
	// LineInterrupted 读不下去（中断 / 流坏了）：`LineResult.Err` 里带原因。
	LineInterrupted
	LineNoTerminal
)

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

type LineResult struct {
	Text string
	Kind LineKind
	// Err 出错 / 没有终端时的原因（`LineInput` / `LineEOF` 时为 nil）。
	Err error
}

type Stream struct {
	// In 输入流（生产 = `os.Stdin`）。`ReadSecretHidden` 要求它是 `*os.File`
	//（关回显要文件描述符）；`ReadLineEOF` 任何 `io.Reader` 都收。
	In     io.Reader
	Reader *bufio.Reader
	// Out 提示语的落点（生产 = CLI 那条 stdout）。
	Out io.Writer
	// TTY `In` 是不是交互终端（由 `SystemStream` 探测后写进来）。
	TTY         bool
	Interactive bool
}

// NewReader 造一个"只读一次一行"的缓冲读入器（调用方持有一份、反复传给读原语）。
func NewReader(in io.Reader) *bufio.Reader {
	if reader, ok := in.(*bufio.Reader); ok {
		return reader
	}
	return bufio.NewReader(in)
}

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

func ReadLineEOF(stream Stream, prompt string) LineResult {
	if stream.Reader == nil && stream.In == nil {
		return LineResult{Kind: LineNoTerminal,
			Err: errors.New("没有可读的输入流（`Stream.In` / `Stream.Reader` 都是空的）")}
	}
	if stream.Interactive && !stream.TTY {
		return LineResult{Kind: LineNoTerminal, Err: ErrNoTerminal}
	}
	writePrompt(stream.Out, prompt)
	return readOneLine(stream)
}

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
	defer func() { _ = restore() }()
	return readOneLine(stream)
}

// ErrNoTerminal 是"没有交互终端"那一档的原因（文案面向用户，不再包一层）。
var ErrNoTerminal = errors.New(
	"没有交互终端（输入流不是 tty），读不到输入；非交互场景请用 `--yes` / 显式参数")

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
