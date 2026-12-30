package mcp_test

import (
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

func TestConcurrentCallsUseIsolatedContext(t *testing.T) {
	ctx := tools.NewToolContext(
		models.ProjectProfile{Root: t.TempDir()},
		models.EnvFingerprint{},
		t.TempDir(),
	)
	// ExecCommand needs the subprocess gate, and reads its timeout and output
	// limit from Config and context fields. A private pointer in Config lets
	// both calls run that lookup concurrently and proves they have separate
	// contexts without starting a host command.
	t.Setenv("DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS", "1")
	t.Setenv("DEPLOYFIX_AGENT_ALLOW_WRITE", "1")
	ctx.Config = map[string]any{
		"approval": map[string]any{"tier0": "auto"},
		"agent": map[string]any{
			"command_timeout_s":      30,
			"command_idle_timeout_s": 30,
		},
	}

	reg := tools.NewToolRegistry()
	var entered atomic.Int32
	bothEntered := make(chan struct{})
	reg.MustRegister(tools.ToolSpec{
		Name:        "isolation_probe",
		Description: "test-only concurrent context observation",
		Parameters:  pyjson.NewObjectFrom(pyjson.F("type", "object")),
		Handler: func(_ tools.Deps, _ *pyjson.Object, _ *tools.ToolContext) tools.ToolResult {
			if entered.Add(1) == 2 {
				close(bothEntered)
			}
			return tools.ToolResult{OK: true, Output: "context reached"}
		},
	})
	handler := mcp.CallHandler{Registry: reg, Context: ctx, WriteGate: true}
	requests := []mcp.Request{
		callRequest(t, 1),
		callRequest(t, 2),
	}

	responses := make(chan mcp.Response, len(requests))
	for _, request := range requests {
		request := request
		go func() { responses <- mcp.HandleWithCall(handler, request) }()
	}

	select {
	case <-bothEntered:
	case <-time.After(5 * time.Second):
		t.Logf("entered=%d", entered.Load())
		t.Fatal("concurrent tool calls did not enter isolated contexts together")
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for range requests {
		select {
		case response := <-responses:
			var envelope struct {
				OK     bool   `json:"ok"`
				Output string `json:"output"`
			}
			text := toolResultText(t, response)
			if err := json.Unmarshal([]byte(text), &envelope); err != nil ||
				!envelope.OK || envelope.Output != "context reached" {
				t.Fatalf("unexpected result: %q", text)
			}
		case <-timer.C:
			t.Fatal("concurrent tool calls did not complete")
		}
	}
}

func callRequest(t *testing.T, id int) mcp.Request {
	t.Helper()
	return mcp.Request{
		JSONRPC: "2.0",
		ID:      pyjson.F("id", id),
		Method:  "tools/call",
		Params: pyjson.NewObjectFrom(
			pyjson.F("name", "isolation_probe"),
			pyjson.F("arguments", pyjson.NewObjectFrom()),
		),
	}
}

func toolResultText(t *testing.T, response mcp.Response) string {
	t.Helper()
	if response.Result == nil {
		t.Fatal("tools/call returned no result")
	}
	content, _ := response.Result.Get("content")
	items, _ := content.([]any)
	if len(items) == 0 {
		t.Fatal("tools/call returned no content")
	}
	item, _ := items[0].(*pyjson.Object)
	text, _ := item.Get("text")
	value, _ := text.(string)
	return value
}
