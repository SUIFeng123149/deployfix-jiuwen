package mcp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"deployfix/src/internal/tools"
)

const (
	// ConfirmationTokenEnv is set by the host after it has approved one
	// specific, human-readable plan. It is not a blanket write switch.
	ConfirmationTokenEnv = "DEPLOYFIX_MCP_CONFIRM_TOKEN"
	// ConfirmationContextEnv binds that token to one project and intent.
	ConfirmationContextEnv = "DEPLOYFIX_MCP_CONFIRM_CONTEXT"
	// ConfirmationKeyEnv is supplied as a private MCP env value. The key is
	// used to verify the complete reviewed action, and never printed.
	ConfirmationKeyEnv = "DEPLOYFIX_MCP_CONFIRM_KEY"
)

func approvalDigest(request tools.ApprovalRequest) string {
	material := strings.Join([]string{
		request.Kind,
		request.Command,
		request.Description,
		request.Diff,
		request.PlanVerification,
		strings.Join(request.Argv, "\x00"),
		strings.Join(request.PlanSteps, "\x00"),
	}, "\x1f")
	return material
}

// ActionDigest exposes the canonical action representation for approval
// tooling and tests. It may be shown to an operator; the key must not be.
func ActionDigest(request tools.ApprovalRequest) string {
	return approvalDigest(request)
}

// ApprovalActionSHA256 returns the exact digest a host places in
// DEPLOYFIX_MCP_APPROVE_ACTION.
func ApprovalActionSHA256(request tools.ApprovalRequest) string {
	sum := sha256.Sum256([]byte(approvalDigest(request)))
	return hex.EncodeToString(sum[:])
}

// ApprovalTokenForTooling derives the one-action token for a reviewed action.
// The caller owns the secret and must not print it.
func ApprovalTokenForTooling(request tools.ApprovalRequest, context, key string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(strings.TrimSpace(context) + "\x1e" + approvalDigest(request)))
	return hex.EncodeToString(mac.Sum(nil))
}

// ConfirmationContext returns the exact project binding a host includes when
// it approves an action.
func ConfirmationContext(projectRoot string) string {
	root := projectRoot
	if root == "" {
		root, _ = os.Getwd()
	}
	if path, err := filepath.Abs(root); err == nil {
		root = filepath.Clean(path)
	}
	if os.PathSeparator == '\\' {
		root = strings.ToLower(root)
	}
	return root
}

// ConfirmReviewedAction is the explicit one-shot approval API. The host
// supplies DEPLOYFIX_MCP_APPROVE_ACTION=<approval digest> and
// DEPLOYFIX_MCP_CONFIRM_TOKEN=<HMAC of the context and exact action>.
func ConfirmReviewedAction(getenv func(string) string) func(tools.ApprovalRequest) bool {
	return GeneralConfirm(getenv)
}

// GeneralConfirm requires a signed, project-scoped approval. A write switch
// alone or an invented token does not authorize any tool.
func GeneralConfirm(getenv func(string) string) func(tools.ApprovalRequest) bool {
	return func(request tools.ApprovalRequest) bool {
		if getenv == nil || !WriteGateOpen(getenv) {
			return false
		}
		return validateConfirmation(getenv, request)
	}
}

func validateConfirmation(getenv func(string) string,
	request tools.ApprovalRequest) bool {
	context := strings.TrimSpace(getenv(ConfirmationContextEnv))
	token := strings.TrimSpace(getenv(ConfirmationTokenEnv))
	approved := strings.TrimSpace(getenv("DEPLOYFIX_MCP_APPROVE_ACTION"))
	key := []byte(getenv(ConfirmationKeyEnv))
	if context == "" || token == "" || len(key) < 32 {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(context + "\x1e" + approvalDigest(request)))
	expected := hex.EncodeToString(mac.Sum(nil))
	sum := sha256.Sum256([]byte(approvalDigest(request)))
	return approved == hex.EncodeToString(sum[:]) &&
		hmac.Equal([]byte(token), []byte(expected))
}

// IntrospectionTools are safe to inspect deployment state after installation.
func IntrospectionTools(name string) bool {
	return AllowedByDefault(name) || name == "verify_probe" ||
		name == "env_plan" || name == "wait_service_ready"
}
