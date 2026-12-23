package main

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/models"
	"deployfix/src/internal/tools"
)

func TestSignedApprovalWritesOneExactAction(t *testing.T) {
	root := t.TempDir()
	key := strings.Repeat("k", 32)
	context := mcp.ConfirmationContext(root)
	writeFile(t, filepath.Join(root, "approved.txt"), "before\n")
	request := tools.ApprovalRequest{
		Kind: "patch", Tier: 1, Description: "修改 approved.txt（65 字符 diff）",
		Diff: "--- a/approved.txt\n+++ b/approved.txt\n@@ -1 +1 @@\n-before\n+after\n",
	}
	env := map[string]string{
		mcp.WriteGateEnv:               "1",
		mcp.ConfirmationContextEnv:     context,
		mcp.ConfirmationKeyEnv:         key,
		mcp.ConfirmationTokenEnv:       mcp.ApprovalTokenForTooling(request, context, key),
		"DEPLOYFIX_MCP_APPROVE_ACTION": mcp.ApprovalActionSHA256(request),
	}
	approved := mcp.GeneralConfirm(func(name string) string { return env[name] })
	if !approved(request) {
		t.Fatal("exact reviewed action must be approved")
	}
	writeFile(t, filepath.Join(root, "approved.txt"), "before\n")
	ctx := tools.NewToolContext(
		models.ProjectProfile{Root: root}, models.EnvFingerprint{}, t.TempDir())
	input := bufio.NewReader(strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fs_patch","arguments":{"path":"approved.txt","old":"before\n","new":"after\n"}}}` + "\n"))
	handler := mcp.CallHandler{
		Registry: tools.DefaultRegistry(), Context: ctx, WriteGate: true,
		Confirm: approved,
	}
	var output bytes.Buffer
	if err := serve(handler.Registry, handler, input, &output); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "approved.txt"))
	if err != nil || string(data) != "after\n" {
		t.Fatalf("approved file: data=%q err=%v output=%s", data, err, output.String())
	}
}

func TestWriteGateAloneDoesNotApproveMCPCall(t *testing.T) {
	root := t.TempDir()
	ctx := tools.NewToolContext(
		models.ProjectProfile{Root: root}, models.EnvFingerprint{}, t.TempDir())
	input := bufio.NewReader(strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fs_patch","arguments":{"path":"must-not-exist.txt","new":"x\n"}}}` +
			"\n"))
	var output bytes.Buffer
	handler := mcp.CallHandler{
		Registry: tools.DefaultRegistry(), Context: ctx, WriteGate: true,
		Confirm: func(tools.ApprovalRequest) bool { return false },
	}
	if err := serve(handler.Registry, handler, input, &output); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "must-not-exist.txt")); !os.IsNotExist(err) {
		t.Fatalf("write gate alone created a file: %v", err)
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
