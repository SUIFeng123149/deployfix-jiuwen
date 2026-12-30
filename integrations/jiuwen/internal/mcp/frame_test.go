package mcp_test

import (
	"bytes"
	"strings"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/pyjson"
)

// 帧的单行不变量：与引擎协议同口径（NDJSON，一条一行，禁止裸换行）。
func TestReadFrameRejectsHalfFrame(t *testing.T) {
	r := strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1}")
	_, err := mcp.ReadFrame(r)
	if err == nil || !strings.Contains(err.Error(), "半帧") {
		t.Fatalf("want 半帧 error, got %v", err)
	}
}

func TestReadFrameSkipsBlankLines(t *testing.T) {
	r := strings.NewReader("\n\n{\"id\":7}\n")
	line, err := mcp.ReadFrame(r)
	if err != nil {
		t.Fatal(err)
	}
	if string(line) != "{\"id\":7}" {
		t.Fatalf("line = %q", line)
	}
}

func TestWriteFrameIsSingleLine(t *testing.T) {
	payload, err := pyjson.SerializeCompact(pyjson.NewObjectFrom(
		pyjson.F("jsonrpc", "2.0"),
		pyjson.F("id", 1),
		pyjson.F("result", pyjson.NewObjectFrom(pyjson.F("text", "中文")))))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := mcp.WriteFrame(&b, []byte(payload)); err != nil {
		t.Fatal(err)
	}
	if strings.Count(b.String(), "\n") != 1 || !strings.HasSuffix(b.String(), "\n") {
		t.Fatalf("frame must be exactly one line: %q", b.String())
	}
	if !strings.Contains(b.String(), "中文") {
		t.Fatalf("非 ASCII 不该被转义: %q", b.String())
	}
}

// 帧内出现裸换行必须响亮报错，而不是写出半帧。
func TestWriteFrameRejectsEmbeddedNewline(t *testing.T) {
	var b bytes.Buffer
	if err := mcp.WriteFrame(&b, []byte("{\"a\":\"x\ny\"}")); err == nil {
		t.Fatal("want error for embedded newline")
	}
	if b.Len() != 0 {
		t.Fatalf("nothing should be written on error: %q", b.String())
	}
}
