package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// MCP owns request ids; this transport owns strict frame ordering.
func TestServePreservesRequestResponseOrder(t *testing.T) {
	var entered atomic.Int32
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	reg := tools.NewToolRegistry()
	reg.MustRegister(tools.ToolSpec{
		Name:        "ordered_stdio_probe",
		Description: "test-only stdio response ordering",
		Parameters:  pyjson.NewObjectFrom(pyjson.F("type", "object")),
		Handler: func(_ tools.Deps, _ *pyjson.Object, _ *tools.ToolContext) tools.ToolResult {
			if entered.Add(1) == 1 {
				close(firstEntered)
				<-releaseFirst
				return tools.ToolResult{OK: true, Output: "first"}
			}
			return tools.ToolResult{OK: true, Output: "second"}
		},
	})
	ctx := tools.NewToolContext(models.ProjectProfile{Root: t.TempDir()},
		models.EnvFingerprint{}, t.TempDir())
	handler := mcp.CallHandler{Registry: reg, Context: ctx, WriteGate: true}
	input := &bufferedFrameReader{frames: [][]byte{
		[]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ordered_stdio_probe","arguments":{}}}`),
		[]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ordered_stdio_probe","arguments":{}}}`),
	}}
	var output bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- serve(reg, handler, input, &output) }()
	select {
	case <-firstEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("first call did not start")
	}
	time.Sleep(50 * time.Millisecond)
	if entered.Load() != 1 || output.Len() != 0 {
		t.Fatalf("later work overtook pending response: entered=%d output=%q",
			entered.Load(), output.String())
	}
	close(releaseFirst)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stdio serve did not finish")
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want two responses: %q", output.String())
	}
	for index, line := range lines {
		var response map[string]any
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			t.Fatal(err)
		}
		if id, _ := response["id"].(float64); int(id) != index+1 {
			t.Fatalf("response order changed: %q", output.String())
		}
	}
}

type bufferedFrameReader struct {
	frames     [][]byte
	framesRead atomic.Int32
}

func (r *bufferedFrameReader) Read(p []byte) (int, error) {
	if len(r.frames) == 0 {
		return 0, io.EOF
	}
	frame := append(append([]byte(nil), r.frames[0]...), '\n')
	r.frames = r.frames[1:]
	r.framesRead.Add(1)
	return copy(p, frame), nil
}
