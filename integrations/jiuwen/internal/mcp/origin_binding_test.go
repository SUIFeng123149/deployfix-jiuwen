package mcp_test

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/integrations/jiuwen/internal/mcp"
	"deployfix/src/internal/tools"
)

func TestReviewedOriginCommandIsBoundToExactApproval(t *testing.T) {
	root := t.TempDir()
	root = filepath.Clean(root)
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"), []byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		mcp.WriteGateEnv: "1", mcp.UnattendedEnv: "1",
	}
	approve := mcp.ConfirmReviewedAction(func(key string) string { return env[key] })
	resolved := `'C:\Program Files\Git\usr\bin\sh.exe' deploy.sh`
	reviewed := tools.ApprovalRequest{
		Kind: "command", Tier: 2, Command: resolved,
		OriginCommand: "sh " + filepath.Join(root, "deploy.sh"),
		OriginArgv:    []string{"sh", filepath.Join(root, "deploy.sh")},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, filepath.Join(root, "deploy.sh")},
	}
	env[mcp.ConfirmationContextEnv] = root
	if !approve(reviewed) {
		t.Fatal("the exact reviewed origin command must be approved")
	}
	missingOrigin := tools.ApprovalRequest{
		Kind: "command", Tier: 2, Command: resolved,
	}
	if mcp.ActionDigest(reviewed) == mcp.ActionDigest(missingOrigin) {
		t.Fatal("origin command must be part of the reviewed action digest")
	}
	dangerous := reviewed
	dangerous.Danger = true
	if mcp.ActionDigest(reviewed) == mcp.ActionDigest(dangerous) {
		t.Fatal("danger classification must be part of the reviewed action digest")
	}
	if approve(missingOrigin) {
		t.Fatal("a resolved command with no reviewed origin must not be approved")
	}
	withoutArgv := reviewed
	withoutArgv.OriginArgv = nil
	if mcp.ActionDigest(reviewed) == mcp.ActionDigest(withoutArgv) {
		t.Fatal("pre-resolution argv must be part of the reviewed action digest")
	}
	if approve(withoutArgv) {
		t.Fatal("a reconstructed origin string without original argv must not be approved")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2, Command: resolved, OriginCommand: "sh -e deploy.sh",
		OriginArgv:   []string{"sh", "-e", "deploy.sh"},
		ResolvedArgv: []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"},
	}) {
		t.Fatal("a different origin command must not reuse the approval")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2, Command: resolved,
		OriginCommand: "sh " + filepath.Join(root, "other.sh"),
		OriginArgv:    []string{"sh", filepath.Join(root, "other.sh")},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, filepath.Join(root, "other.sh")},
	}) {
		t.Fatal("a different origin script must not reuse the approval")
	}
	absolute := `"C:\Program Files\Git\usr\bin\sh.exe" ` +
		filepath.Join(root, "deploy.sh")
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2, Command: absolute,
		OriginCommand: "sh " + filepath.Join(root, "other.sh"),
		OriginArgv:    []string{"sh", filepath.Join(root, "other.sh")},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, filepath.Join(root, "other.sh")},
	}) {
		t.Fatal("a different origin must not bind merely because the display names deploy.sh")
	}
}
