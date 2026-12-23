package mcp_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/tools"
)

func TestConfirmReviewedActionRequiresSignedExactAction(t *testing.T) {
	request := tools.ApprovalRequest{Kind: "command", Tier: 1, Command: "npm test"}
	gateOff := mcp.ConfirmReviewedAction(func(key string) string {
		if key == mcp.ConfirmationTokenEnv {
			return "not-a-blanket-approval"
		}
		return ""
	})
	if gateOff(request) {
		t.Fatal("write gate off must refuse the action")
	}
	action := mcp.ActionDigest(request)
	actionSum := sha256.Sum256([]byte(action))
	context := "d:/projects/example"
	key := strings.Repeat("k", 32)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(context + "\x1e" + action))
	env := map[string]string{
		mcp.WriteGateEnv:               "1",
		mcp.ConfirmationContextEnv:     context,
		mcp.ConfirmationKeyEnv:         key,
		mcp.ConfirmationTokenEnv:       hex.EncodeToString(mac.Sum(nil)),
		"DEPLOYFIX_MCP_APPROVE_ACTION": hex.EncodeToString(actionSum[:]),
	}
	approved := mcp.ConfirmReviewedAction(func(name string) string { return env[name] })
	if !approved(request) {
		t.Fatal("signed exact action should be approved")
	}
	if approved(tools.ApprovalRequest{Kind: "command", Tier: 1, Command: "npm publish"}) {
		t.Fatal("approval must not permit a different action")
	}
}
