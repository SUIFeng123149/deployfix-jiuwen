package agentstdio

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

// TestReadLineReturnsBeforeTheWriterCloses —— 长连接上**不关 stdin 也必须回帧**。
//
// v0.56.150 用真 sshd 走 `remote deploy` 抓到的：旧实现用 `Peek(4096)` 去等一整块，
// 而 stdio 通道对端发完一帧就在等回帧、不会再有第二批字节 —— 于是两边各等各的，
// hello 发出去石沉大海，通道永远打不开（还伪装成「ssh 连不上」）。
func TestReadLineReturnsBeforeTheWriterCloses(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	defer reader.Close()

	done := make(chan string, 1)
	go func() {
		line, err := readLine(bufio.NewReaderSize(reader, readChunk), 8<<20)
		if err != nil && err != io.EOF {
			done <- "读失败：" + err.Error()
			return
		}
		done <- string(line)
	}()

	if _, err := writer.Write([]byte("{\"id\": 1}\n")); err != nil {
		t.Fatalf("写不进去：%v", err)
	}
	select {
	case got := <-done:
		if got != "{\"id\": 1}\n" {
			t.Fatalf("读到 %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("对端没有关闭 stdin，readLine 就永远不返回了（长连接上通道永远打不开）")
	}
}

// TestReadLineStillCountsOversizeBytes —— 收窄读取**不许**改变超长帧的字节计数口径。
func TestReadLineStillCountsOversizeBytes(t *testing.T) {
	payload := strings.Repeat("a", 64)
	line, err := readLine(bufio.NewReaderSize(bytes.NewReader([]byte(payload)), readChunk), 16)
	if err == nil {
		t.Fatal("超长行应当报错")
	}
	if len(line) != 16 {
		t.Fatalf("读了 %d 字节，期望 16（与参考实现 readline(limit) 同口径）", len(line))
	}
}

// TestReadLineHandlesTwoFramesInOneBufferedChunk —— 一次写进两帧时不许吞掉第二帧。
func TestReadLineHandlesTwoFramesInOneBufferedChunk(t *testing.T) {
	r := bufio.NewReaderSize(bytes.NewReader([]byte("one\ntwo\n")), readChunk)
	first, err := readLine(r, 8<<20)
	if err != nil || string(first) != "one\n" {
		t.Fatalf("第一帧 %q（err=%v）", first, err)
	}
	second, err := readLine(r, 8<<20)
	if err != nil || string(second) != "two\n" {
		t.Fatalf("第二帧 %q（err=%v）", second, err)
	}
}
