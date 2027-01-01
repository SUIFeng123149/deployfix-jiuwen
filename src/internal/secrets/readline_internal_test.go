package secrets

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestReadLineEOFSeparatesEmptyLineFromEOF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "answers.txt")
	if err := os.WriteFile(path, []byte("alice\n\nbob"), 0o600); err != nil {
		t.Fatalf("写临时文件失败：%v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("打开临时文件失败：%v", err)
	}
	defer func() { _ = file.Close() }()

	stream := Stream{In: file, Reader: bufio.NewReader(file), Out: io.Discard}
	want := []struct {
		text string
		kind LineKind
	}{
		{"alice", LineInput},
		{"", LineInput},
		{"bob", LineInput},
		{"", LineEOF},
		{"", LineEOF}, // 到家之后再读还是 EOF（不是"再问一次"）
	}
	for index, item := range want {
		got := ReadLineEOF(stream, "")
		if got.Kind != item.kind || got.Text != item.text {
			t.Fatalf("第 %d 次读：拿到 (%s, %q)，期望 (%s, %q)（err=%v）",
				index+1, got.Kind, got.Text, item.kind, item.text, got.Err)
		}
	}
}

func TestReadLineEOFReadsRealPipeUntilEOF(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("造管道失败：%v", err)
	}
	defer func() { _ = reader.Close() }()
	if _, err := writer.WriteString("only-line\n"); err != nil {
		t.Fatalf("写管道失败：%v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("关写端失败：%v", err)
	}
	stream := Stream{In: reader, Reader: bufio.NewReader(reader), Out: io.Discard}
	if got := ReadLineEOF(stream, ""); got.Kind != LineInput || got.Text != "only-line" {
		t.Fatalf("管道第一行：拿到 (%s, %q)，期望 (LineInput, \"only-line\")", got.Kind, got.Text)
	}
	if got := ReadLineEOF(stream, ""); got.Kind != LineEOF {
		t.Fatalf("管道读完：拿到 %s，期望 LineEOF（err=%v）", got.Kind, got.Err)
	}
	if got := ReadLineEOF(stream, ""); got.Kind != LineEOF {
		t.Fatalf("管道读完再读：拿到 %s，期望 LineEOF", got.Kind)
	}
}

func TestReadLineEOFInterruptedWhenStreamIsClosed(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("造管道失败：%v", err)
	}
	defer func() { _ = writer.Close() }()

	done := make(chan LineResult, 1)
	go func() {
		done <- ReadLineEOF(Stream{In: reader, Reader: bufio.NewReader(reader),
			Out: io.Discard}, "")
	}()
	time.Sleep(50 * time.Millisecond)
	if err := reader.Close(); err != nil {
		t.Fatalf("关读端失败：%v", err)
	}
	select {
	case got := <-done:
		if got.Kind != LineInterrupted {
			t.Fatalf("流被关掉时拿到 %s（err=%v），期望 LineInterrupted", got.Kind, got.Err)
		}
		if got.Err == nil {
			t.Fatalf("LineInterrupted 必须带原因（Err 为 nil 时调用方无从解释）")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("读原语没有被关流唤醒（真的会 hang —— 那正是不许的形状）")
	}
}

func TestReadLineEOFNonInteractiveNeverReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "piped.txt")
	if err := os.WriteFile(path, []byte("keep-me\n"), 0o600); err != nil {
		t.Fatalf("写临时文件失败：%v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("打开临时文件失败：%v", err)
	}
	defer func() { _ = file.Close() }()
	reader := bufio.NewReader(file)

	out := &bytes.Buffer{}
	askStream := Stream{In: file, Reader: reader, Out: out, TTY: false, Interactive: true}
	got := ReadLineEOF(askStream, "请提供项目路径或 git URL > ")
	if got.Kind != LineNoTerminal {
		t.Fatalf("非交互终端 + Interactive：拿到 %s，期望 LineNoTerminal", got.Kind)
	}
	if !errors.Is(got.Err, ErrNoTerminal) {
		t.Fatalf("非交互终端那一档必须带 ErrNoTerminal：%v", got.Err)
	}
	if out.Len() != 0 {
		t.Fatalf("非交互终端上连提示语都不该打（用户看不见、只会脏管道）：%q", out.String())
	}
	scripted := ReadLineEOF(Stream{In: file, Reader: reader, Out: io.Discard}, "")
	if scripted.Kind != LineInput || scripted.Text != "keep-me" {
		t.Fatalf("非交互那一档把字节读走了（拿到 %s, %q）—— 那正是「绝不 hang」的反面",
			scripted.Kind, scripted.Text)
	}
}

func TestReadLineEOFNonInteractiveReadsScriptedInput(t *testing.T) {
	stream := Stream{In: strings.NewReader("y\n"), Out: io.Discard, TTY: false}
	if got := ReadLineEOF(stream, ""); got.Kind != LineInput || got.Text != "y" {
		t.Fatalf("脚本输入：拿到 (%s, %q)，期望 (LineInput, \"y\")", got.Kind, got.Text)
	}
	if got := ReadLineEOF(stream, ""); got.Kind != LineEOF {
		t.Fatalf("脚本输入读尽：拿到 %s，期望 LineEOF", got.Kind)
	}
}

func TestReadLineEOFWithoutStreamIsLoud(t *testing.T) {
	got := ReadLineEOF(Stream{}, "> ")
	if got.Kind != LineNoTerminal || got.Err == nil {
		t.Fatalf("空 Stream：拿到 (%s, err=%v)，期望 LineNoTerminal + 非 nil error",
			got.Kind, got.Err)
	}
}

// TestReadLineEOFWritesPromptAndTrimsCRLF 提示语先写后读；CRLF 的行尾要剥掉。
func TestReadLineEOFWritesPromptAndTrimsCRLF(t *testing.T) {
	out := &bytes.Buffer{}
	stream := Stream{In: strings.NewReader("value\r\n"), Out: out}
	got := ReadLineEOF(stream, "生成目录 [x] > ")
	if got.Kind != LineInput || got.Text != "value" {
		t.Fatalf("CRLF 行：拿到 (%s, %q)，期望 (LineInput, \"value\")", got.Kind, got.Text)
	}
	if out.String() != "生成目录 [x] > " {
		t.Fatalf("提示语没写到 Out：%q", out.String())
	}
}

func TestOneReaderSurvivesTheWholeDialog(t *testing.T) {
	answers := "1\n2\n3\n0\n"
	source := strings.NewReader(answers)
	stream := Stream{In: source, Reader: bufio.NewReader(source), Out: io.Discard}
	got := []string{}
	for index := 0; index < 4; index++ {
		result := ReadLineEOF(stream, "")
		if result.Kind != LineInput {
			t.Fatalf("第 %d 次读拿到 %s（err=%v），期望 LineInput", index+1, result.Kind, result.Err)
		}
		got = append(got, result.Text)
	}
	if strings.Join(got, ",") != "1,2,3,0" {
		t.Fatalf("四段对话读出来的是 %v（有字节被吃掉）", got)
	}
	if got := ReadLineEOF(stream, ""); got.Kind != LineEOF {
		t.Fatalf("四段问完之后应当到家（LineEOF），拿到 %s", got.Kind)
	}
}

func TestReadSecretHiddenRefusesWithoutTerminal(t *testing.T) {
	// 真文件（是 `*os.File`，但不是终端）。
	path := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(path, []byte("hunter2\n"), 0o600); err != nil {
		t.Fatalf("写临时文件失败：%v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("打开临时文件失败：%v", err)
	}
	defer func() { _ = file.Close() }()
	reader := bufio.NewReader(file)
	got := ReadSecretHidden(Stream{In: file, Reader: reader, Out: io.Discard}, "密码（输入不回显）> ")
	if got.Kind != LineNoTerminal || !errors.Is(got.Err, ErrNoTerminal) {
		t.Fatalf("真文件上读密值：拿到 (%s, err=%v)，期望 LineNoTerminal + ErrNoTerminal",
			got.Kind, got.Err)
	}
	if rest, _ := io.ReadAll(reader); strings.TrimSpace(string(rest)) != "hunter2" {
		t.Fatalf("非终端那一档把密值读走了：%q", string(rest))
	}
	// 真管道（也不是终端）。
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("造管道失败：%v", err)
	}
	defer func() { _ = readEnd.Close() }()
	defer func() { _ = writeEnd.Close() }()
	if got := ReadSecretHidden(Stream{In: readEnd, Reader: bufio.NewReader(readEnd),
		Out: io.Discard, TTY: true}, "> "); got.Kind != LineNoTerminal {
		t.Fatalf("管道上读密值（元数据谎称 TTY）：拿到 %s，期望 LineNoTerminal（真终端判定说了算）",
			got.Kind)
	}
}

func TestReadSecretHiddenOnRealTerminalHidesEcho(t *testing.T) {
	master, slave, err := openPTY()
	if err != nil {
		t.Skipf("这一平台/环境开不了伪终端（无法在本机判「不回显」）：%v", err)
	}
	defer func() { _ = master.Close() }()
	defer func() { _ = slave.Close() }()

	const secret = "s3cr3t-not-echoed"
	done := make(chan LineResult, 1)
	go func() {
		done <- ReadSecretHidden(Stream{In: slave, Reader: bufio.NewReader(slave),
			Out: io.Discard, TTY: true}, "密码（输入不回显）> ")
	}()

	hidden := false
	for attempt := 0; attempt < 200; attempt++ {
		enabled, err := echoEnabled(slave)
		if err == nil && !enabled {
			hidden = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !hidden {
		t.Fatal("读密值时从设备上的 ECHO 还是开着的（「不回显」没有真的发生）")
	}

	if _, err := master.WriteString(secret + "\n"); err != nil {
		t.Fatalf("往主设备写输入失败：%v", err)
	}
	var got LineResult
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("读密值没有被喂进去的输入唤醒")
	}
	if got.Kind != LineInput || got.Text != secret {
		t.Fatalf("读密值拿到 (%s, %q)，期望 (LineInput, %q)（err=%v）",
			got.Kind, got.Text, secret, got.Err)
	}
	restored := false
	for attempt := 0; attempt < 200; attempt++ {
		enabled, err := echoEnabled(slave)
		if err == nil && enabled {
			restored = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !restored {
		t.Fatal("读完密值之后回显没有恢复（终端被留在关回显的状态）")
	}
	echoedCh := make(chan string, 1)
	go func() {
		echoed := make([]byte, 512)
		count, _ := master.Read(echoed)
		echoedCh <- string(echoed[:count])
	}()
	select {
	case text := <-echoedCh:
		if strings.Contains(text, secret) {
			t.Fatalf("密值被回显了：主设备上读回 %q", text)
		}
	case <-time.After(200 * time.Millisecond):
	}
}

func TestEchoRoundTripOnThisMachine(t *testing.T) {
	ok, detail := EchoRoundTrip()
	if !ok {
		t.Skipf("本机做不了回显自证（%s/%s）：%s", runtime.GOOS, runtime.GOARCH, detail)
	}
	t.Logf("回显自证：%s", detail)
}

func TestSystemStreamWiresTTYAndOut(t *testing.T) {
	out := &bytes.Buffer{}
	stream := SystemStream(out)
	if stream.In != os.Stdin {
		t.Fatal("SystemStream 的 In 不是 os.Stdin")
	}
	if stream.TTY != isTerminalFile(os.Stdin) {
		t.Fatal("SystemStream 的 TTY 不是探测出来的（与 isTerminalFile 不一致）")
	}
	if !stream.Interactive {
		t.Fatal("SystemStream 默认必须按「要问到真人」建面（ask 的四段对话框就是它）")
	}
	if stream.Out != out {
		t.Fatal("SystemStream 的 Out 不是调用方给的那条流")
	}
	if stream.Reader == nil {
		t.Fatal("SystemStream 必须带上那个唯一的缓冲读入器")
	}
}
