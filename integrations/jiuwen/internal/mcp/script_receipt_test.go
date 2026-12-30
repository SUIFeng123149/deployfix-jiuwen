package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/tools"
)

func TestScriptReceiptRequiresPrivateNonceAndProjectRoot(t *testing.T) {
	root := t.TempDir()
	storage := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"),
		[]byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ConfirmationContextEnv, root)
	t.Setenv(scriptReceiptRootEnv, storage)
	t.Setenv(scriptReceiptNonceEnv, "receipt-test-123")
	ctx := tools.NewToolContext(models.ProjectProfile{
		Root: root, DeployMethod: "script",
	}, models.NewEnvFingerprint(), root)
	ctx.ScriptEvidence = &tools.ScriptEvidence{
		Path: filepath.Join(root, "deploy.sh"), Stdout: "deployed",
		ExitCode:   0,
		RecordedAt: nowUnix(), Sequence: 1,
	}
	if err := rememberScriptReceipt(root, storage, "receipt-test-123", ctx); err != nil {
		t.Fatal(err)
	}
	receipt := readScriptReceipt(root, storage, "receipt-test-123")
	if receipt == nil || receipt.Stdout != "deployed" {
		t.Fatalf("exact receipt was not available: %+v", receipt)
	}
	if readScriptReceipt(root, storage, "different-request") != nil {
		t.Fatal("a receipt crossed its workflow nonce")
	}
}

func TestScriptReceiptPreservesFailedDeployWithoutPassingIt(t *testing.T) {
	root := t.TempDir()
	storage := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"),
		[]byte("exit 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ConfirmationContextEnv, root)
	evidence := &tools.ScriptEvidence{
		Path: filepath.Join(root, "deploy.sh"), Stdout: "missing config",
		ExitCode: 1, NotFound: true,
		RecordedAt: nowUnix(), Sequence: 3,
	}
	nonce, err := rememberExecutionReceipt(
		root, storage, "receipt-test-failed", evidence)
	if err != nil || nonce != "receipt-test-failed" {
		t.Fatalf("failed execution receipt was not stored: nonce=%q err=%v",
			nonce, err)
	}
	stored := readScriptReceipt(root, storage, "receipt-test-failed")
	if stored == nil || !stored.NotFound || stored.ExitCode != 1 ||
		stored.Stdout != "missing config" {
		t.Fatalf("exact failed execution evidence was not preserved: %+v",
			stored)
	}
}

func TestScriptReceiptStoresNormalizedRootAlias(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"),
		[]byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	storage := t.TempDir()
	evidence := &tools.ScriptEvidence{
		Path: filepath.Join(root, "deploy.sh"), Stdout: "deployed",
		ExitCode:   0,
		RecordedAt: nowUnix(), Sequence: 1,
	}
	upperRoot := strings.ToUpper(root)
	if _, err := rememberExecutionReceipt(
		upperRoot, storage, "receipt-test-root-alias", evidence); err != nil {
		t.Fatal(err)
	}
	if receipt := readScriptReceipt(
		root, storage, "receipt-test-root-alias"); receipt == nil {
		t.Fatal("case-normalized project root lost the deployment receipt")
	}
}

func TestCanonicalProjectRootDoesNotAppendControlBytes(t *testing.T) {
	root := t.TempDir()
	if got := canonicalProjectRoot(root); got != strings.ToLower(filepath.Clean(root)) {
		t.Fatalf("canonical root = %q, want %q", got, root)
	}
}

func TestScriptReceiptForVerifierRequiresExactFreshProjectReceipt(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"),
		[]byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ConfirmationContextEnv, root)
	t.Setenv(scriptReceiptNonceEnv, "receipt-test-456")
	storage := t.TempDir()
	t.Setenv(scriptReceiptRootEnv, storage)
	receipt := scriptReceiptFile{
		Nonce: "receipt-test-456", Root: root, Session: "session-2",
		Path: filepath.Join(root, "deploy.sh"), Stdout: "deployed",
		ExitCode:   0,
		RecordedAt: nowUnix(), Sequence: 2,
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(storage, "receipts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, scriptReceiptName(receipt.Nonce))
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	evidence := readScriptReceipt(root, storage, receipt.Nonce)
	if evidence == nil || evidence.Stdout != "deployed" ||
		evidence.Sequence != 2 {
		t.Fatalf("exact verifier receipt was rejected: %+v", evidence)
	}
	receipt.Session = ""
	raw, _ = json.Marshal(receipt)
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if readScriptReceipt(root, storage, receipt.Nonce) == nil {
		t.Fatal("a receipt whose private file lacked a session was rejected")
	}
	receipt.Session = "session-2"
	receipt.RecordedAt = nowUnix() - 600
	receipt.RecordedAt = 1
	raw, err = json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if readScriptReceipt(root, storage, receipt.Nonce) != nil {
		t.Fatal("an expired receipt authorized verification")
	}
	receipt.RecordedAt = nowUnix()
	receipt.Path = filepath.Join(root, "other.sh")
	raw, _ = json.Marshal(receipt)
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if readScriptReceipt(root, storage, receipt.Nonce) != nil {
		t.Fatal("a non-project deploy script authorized verification")
	}
	receipt.Path = filepath.Join(root, "deploy.sh")
	receipt.ExitCode = 1
	raw, _ = json.Marshal(receipt)
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if readScriptReceipt(root, storage, receipt.Nonce) != nil {
		t.Fatal("a nonzero receipt that was not marked failed authorized verification")
	}
	receipt.Failed = true
	receipt.ExitCode = 1
	raw, _ = json.Marshal(receipt)
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	failed := readScriptReceipt(root, storage, receipt.Nonce)
	if failed == nil || !failed.NotFound || failed.ExitCode != 1 {
		t.Fatalf("valid failed execution was hidden from verifier: %+v", failed)
	}
}
