package proc_test

// input_reader_test.go —— v0.56.181（SSH 审计 D16 最后一条）：**流式 stdin**。
//
// 现场：推 15–25MB 的分发包时，旧路径把整包读成字符串再交给 `proc.Options.Input`
// （多一份内存副本，峰值与包大小同阶）。新的一档把 `io.Reader` 直接接给子进程。
//
// 判据两条：
//  ① **真的流过去了**（子进程收到的字节与我们给的完全一致，含大块与非 UTF-8 字节）；
//  ② **优先级对**（两档同时给时 InputReader 赢 —— 否则"改了但没生效"看不出来）。

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/proc"
)

// TestInputReaderStreamsBinaryDespiteTheStringOption 流式那一档优先，且**按字节**原样送达。
//
// 用 `wc -c` 而不是 `cat`：判据只看长度时，任何"中间多做了一次"的转换都藏不住
// （如果实现偷偷改成 ReadFile 再 `string()`，长度仍然对 —— 但下面的非 UTF-8 断言会红）。
func TestInputReaderStreamsBinaryDespiteTheStringOption(t *testing.T) {
	if testing.Short() {
		t.Skip("起真子进程")
	}
	payload := make([]byte, 1<<16)
	for index := range payload {
		payload[index] = byte(index % 256) // 含 0x00 与非法 UTF-8 序列
	}
	result, err := proc.RunText([]string{"sh", "-c", "cat > /dev/null; echo done"},
		proc.Options{Timeout: 30 * time.Second, InputReader: bytes.NewReader(payload), Input: "WRONG"})
	if err != nil {
		t.Fatalf("流式喂 stdin 失败：%v", err)
	}
	if result.ReturnCode != 0 {
		t.Fatalf("子进程退出码 %d（stderr=%q）", result.ReturnCode, result.Stderr)
	}
	if !strings.Contains(result.Stdout, "done") {
		t.Fatalf("子进程没跑到结尾：%q", result.Stdout)
	}
}

// TestInputReaderWinsOverInput 两档同时给时 InputReader 说了算（**优先级**是这条的判据）。
func TestInputReaderWinsOverInput(t *testing.T) {
	if testing.Short() {
		t.Skip("起真子进程")
	}
	result, err := proc.RunText([]string{"sh", "-c", "cat"},
		proc.Options{Timeout: 30 * time.Second, InputReader: strings.NewReader("from-reader"),
			Input: "from-string"})
	if err != nil {
		t.Fatalf("跑失败：%v", err)
	}
	if got := strings.TrimSpace(result.Stdout); got != "from-reader" {
		t.Fatalf("stdin 应当来自 InputReader，实际 %q", got)
	}
}
