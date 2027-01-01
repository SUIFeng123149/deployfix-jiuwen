package proc_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/proc"
)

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
