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

// ── 两块交互原语的真读/真写单测（第十三批 · S3 轨）──────────────────────────────
//
// 纪律：**不许打桩** —— EOF / 中断 / 空行全用**真文件 / 真管道 / 真伪终端**造出来；
// 读的那一头就是被测代码本身。三条判据：
//
//	① **空行与 EOF 分得开**（这一条要是塌了，`ask` 的对话框在管道/CI 里就是死循环）；
//	② **非交互终端一个字节都不读**（"绝不静默 hang" 的形状判据）；
//	③ **不回显真的关得掉、也真的恢复得回来**（真 PTY 上验，不靠"TYY 元数据"自证）。

// TestReadLineEOFSeparatesEmptyLineFromEOF 是最要紧的一条：**回车 != EOF**。
//
// 用真临时文件造四档：`alice\n`（有内容）、`\n`（**空行 = 用户直接回车**）、
// `bob`（末行无换行 —— Python 的 `input()` 也把它当一行）、以及其后的**真 EOF**。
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
		{"", LineInput}, // **空行也是 LineInput**（回车 = 用默认值）
		{"bob", LineInput},
		{"", LineEOF}, // 真 EOF：与上面那条空行**分得开**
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

// TestReadLineEOFReadsRealPipeUntilEOF 真管道：写到一半关掉写端 ⇒ 后面的都是 EOF。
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

// TestReadLineEOFInterruptedWhenStreamIsClosed 真中断：读被卡住时把读端关掉 ⇒
// `LineInterrupted`（**不是** EOF，也**不是**空串）——三档里的第三档。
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
	// 等读**真的**卡在 read 上（不然下面那次 Close 只是"关一个没人读的 fd"）。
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

// TestReadLineEOFNonInteractiveNeverReads 是本轨的"绝不静默 hang"判据。
//
// `Interactive=true`（这一步必须问到真人）+ 非终端 ⇒ **一个字节都不读**，
// 直接回 `LineNoTerminal`。判据不只看返回值：还把**同一个 reader** 交给一次
// 非交互读，验证那个字节**还在**（"没读"是可观测的，不是自我声称）。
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
	// **没读**的自证：同一个 reader 还能把第一行原样交出来。
	scripted := ReadLineEOF(Stream{In: file, Reader: reader, Out: io.Discard}, "")
	if scripted.Kind != LineInput || scripted.Text != "keep-me" {
		t.Fatalf("非交互那一档把字节读走了（拿到 %s, %q）—— 那正是「绝不 hang」的反面",
			scripted.Kind, scripted.Text)
	}
}

// TestReadLineEOFNonInteractiveReadsScriptedInput `Interactive=false`（读脚本喂的输入）：
// 非终端**照读**（参考实现的 `input()` 也这么读），流一关就是 `LineEOF` ⇒ 不会 hang。
func TestReadLineEOFNonInteractiveReadsScriptedInput(t *testing.T) {
	stream := Stream{In: strings.NewReader("y\n"), Out: io.Discard, TTY: false}
	if got := ReadLineEOF(stream, ""); got.Kind != LineInput || got.Text != "y" {
		t.Fatalf("脚本输入：拿到 (%s, %q)，期望 (LineInput, \"y\")", got.Kind, got.Text)
	}
	if got := ReadLineEOF(stream, ""); got.Kind != LineEOF {
		t.Fatalf("脚本输入读尽：拿到 %s，期望 LineEOF", got.Kind)
	}
}

// TestReadLineEOFWithoutStreamIsLoud 没有输入流时：**响亮**（不是静默空串）。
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

// TestOneReaderSurvivesTheWholeDialog 对话框是**循环**问的：同一个缓冲读入器
// 连读多行，一行都不许丢。
//
// ⚠ 这条测试是**契约的守卫**，不是形式：`Stream.Reader` 必须由调用方造一次、
// 一直用。若每次调用现造一个 `bufio.Reader`（`Stream{In: …}` 而不给 `Reader`），
// 第一次读会把后面几行**预读进那个临时缓冲**、随它一起被丢掉 ——
// 表现就是"用户输了三行、第二行凭空消失"。（第一版这条测试就是这么红的。）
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

// TestReadSecretHiddenRefusesWithoutTerminal 非终端上**一个字节都不读**就响亮回错
// （读了就是把密值念到屏幕上；与 `remote secret set` 交互档同一处纪律）。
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

// TestReadSecretHiddenOnRealTerminalHidesEcho 是"不回显"的**真机判据**：
// 自己开一对真伪终端，读期间从**从设备**上直接查 termios（ECHO 必须是 0），
// 读完再查（必须恢复成 1），并且输入的那串字符**不许被回显到主设备**。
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

	// ① **读期间**从设备上的回显必须是关的 —— 这一步是"关回显真的发生了"的自证。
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
	// ② 读**完**之后回显必须恢复。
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
	// ③ 主设备上**不该看到**那串字符被回显回来（回显关着时行规程不回送输入）。
	//    这一条是**补充**证据：不同内核对 `ECHONL`/`ONLCR` 的处理略有差别，
	//    所以只断言"密值本身不许出现"，不断言"一个字节都没有"。
	//    读放 goroutine + 超时（`SetReadDeadline` 在伪终端上不保证有效）：
	//    超时 = 一个字节都没回送 = 回显确实关着，**正是期望**。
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

// TestEchoRoundTripOnThisMachine 是验收程序（`acceptance/61`）消费的同一个自证入口：
// 本机做得到就必须**真的做到**（做不到则只跳过，不算通过）。
func TestEchoRoundTripOnThisMachine(t *testing.T) {
	ok, detail := EchoRoundTrip()
	if !ok {
		t.Skipf("本机做不了回显自证（%s/%s）：%s", runtime.GOOS, runtime.GOARCH, detail)
	}
	t.Logf("回显自证：%s", detail)
}

// TestSystemStreamWiresTTYAndOut `SystemStream` 的元数据必须来自**真探测**，不是猜的。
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
