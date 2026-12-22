package approval_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/integrations/jiuwen/internal/approval"
)

func signedTestReceipt(t *testing.T, receipt approval.Receipt) (string, string) {
	t.Helper()
	tokenPath := filepath.Join(t.TempDir(), "test-deploy-key")
	token := strings.Repeat("a1", 32)
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := approval.Encode(receipt, token)
	if err != nil {
		t.Fatal(err)
	}
	return raw, tokenPath
}

func TestTokenBoundReceiptWireFormat(t *testing.T) {
	root := t.TempDir()
	argv := []string{"docker", "compose", "-f", filepath.Join(root, "compose.yaml"), "up", "-d"}
	receipt := approval.New("deployfix-check deploy", root, "compose", argv, time.Minute)
	raw, err := approval.Encode(receipt, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"schema", "version", "id", "action", "target", "method", "argv", "command_sha256",
		"nonce", "issued_at", "expires_at", "token_sha256",
	} {
		if _, ok := fields[name]; !ok {
			t.Errorf("wire receipt lacks %q", name)
		}
	}
	if _, ok := fields["mac"]; ok {
		t.Error("the receipt must not contain the obsolete MAC field")
	}
}

func TestReceiptIsBoundToOneDeployActionAndOneUse(t *testing.T) {
	root := t.TempDir()
	argv := []string{"docker", "compose", "up", "-d", "--build"}
	receipt := approval.New("deployfix-check deploy", root, "compose", argv, time.Hour)
	raw, tokenPath := signedTestReceipt(t, receipt)
	request := approval.Request{
		Action: "deployfix-check deploy", Target: root, Method: "compose", Argv: argv,
	}
	ledger := filepath.Join(t.TempDir(), "ledger")
	if !approval.Consume(raw, tokenPath, request, ledger) {
		t.Fatal("the exact approved action must match once")
	}
	if approval.Consume(raw, tokenPath, request, ledger) {
		t.Fatal("an approval must never be reusable")
	}
}

func TestCrossProcessConsumeHasExactlyOneWinner(t *testing.T) {
	root := t.TempDir()
	argv := []string{"echo", "approved"}
	receipt := approval.New("test action", root, "compose", argv, time.Hour)
	raw, tokenPath := signedTestReceipt(t, receipt)
	ledger := filepath.Join(t.TempDir(), "ledger")
	req, err := json.Marshal(approval.Request{Action: "test action", Target: root,
		Method: "compose", Argv: argv})
	if err != nil {
		t.Fatal(err)
	}
	gates := make(chan struct{})
	winners := make(chan int, 2)
	for index := 0; index < 2; index++ {
		go func() {
			cmd := exec.Command(os.Args[0], "-test.run=TestApprovalLedgerHelperProcess")
			cmd.Dir = filepath.Dir(os.Args[0])
			cmd.Env = append(os.Environ(), "DEPLOYFIX_APPROVAL_HELPER=1",
				"DEPLOYFIX_APPROVAL_RAW="+raw, "DEPLOYFIX_APPROVAL_KEY="+tokenPath,
				"DEPLOYFIX_APPROVAL_REQUEST="+string(req), "DEPLOYFIX_APPROVAL_LEDGER="+ledger)
			<-gates
			output, runErr := cmd.CombinedOutput()
			if runErr != nil || !strings.Contains(string(output), "consume-ok") {
				t.Logf("child runErr=%v output=%s", runErr, output)
				winners <- 0
				return
			}
			winners <- 1
		}()
	}
	gates <- struct{}{}
	gates <- struct{}{}
	total := 0
	for range 2 {
		total += <-winners
	}
	if total != 1 {
		t.Fatalf("cross-process consume winners=%d, want exactly one", total)
	}
}

func TestApprovalLedgerHelperProcess(t *testing.T) {
	if os.Getenv("DEPLOYFIX_APPROVAL_HELPER") != "1" {
		return
	}
	var req approval.Request
	if err := json.Unmarshal([]byte(os.Getenv("DEPLOYFIX_APPROVAL_REQUEST")), &req); err != nil {
		t.Fatal(err)
	}
	if approval.Consume(os.Getenv("DEPLOYFIX_APPROVAL_RAW"),
		os.Getenv("DEPLOYFIX_APPROVAL_KEY"), req,
		os.Getenv("DEPLOYFIX_APPROVAL_LEDGER")) {
		os.Stdout.WriteString("consume-ok\n")
	}
}

func TestReceiptEnforcesTenMinuteMaximum(t *testing.T) {
	receipt := approval.New("deployfix-check deploy", t.TempDir(), "compose",
		[]string{"docker", "compose", "up", "-d"}, time.Hour)
	issued, _ := time.Parse(time.RFC3339Nano, receipt.IssuedAt)
	expires, _ := time.Parse(time.RFC3339Nano, receipt.ExpiresAt)
	if expires.Sub(issued) > 10*time.Minute {
		t.Fatalf("receipt should expire within ten minutes, got %s", expires.Sub(issued))
	}
}

func TestForgedReceiptIsRejected(t *testing.T) {
	root := t.TempDir()
	argv := []string{"docker", "compose", "up", "-d", "--build"}
	receipt := approval.New("deployfix-check deploy", root, "compose", argv, time.Hour)
	_, tokenPath := signedTestReceipt(t, receipt)
	receipt.Argv = []string{"rm", "-rf", root}
	receipt.CommandSHA256 = commandSHA256(root, "compose", receipt.Argv)
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if approval.Consume(string(raw), tokenPath, approval.Request{
		Action: receipt.Action, Target: root, Method: "compose", Argv: receipt.Argv,
	}, filepath.Join(t.TempDir(), "a")) {
		t.Fatal("a changed argv must invalidate the receipt even after changing its hash")
	}
	sum := sha256.Sum256([]byte("different command"))
	receipt.CommandSHA256 = "sha256:" + hex.EncodeToString(sum[:])
	receipt.Argv = []string{"docker", "compose", "up", "-d", "--build"}
	raw, _ = json.Marshal(receipt)
	if approval.Consume(string(raw), tokenPath, approval.Request{
		Action: receipt.Action, Target: root, Method: "compose", Argv: receipt.Argv,
	}, filepath.Join(t.TempDir(), "b")) {
		t.Fatal("a mismatched command hash must be rejected")
	}
}

func commandSHA256(target, method string, argv []string) string {
	payload, _ := json.Marshal(struct {
		Target string
		Method string
		Argv   []string
	}{target, method, argv})
	sum := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestReceiptDoesNotAuthorizeAnotherCommand(t *testing.T) {
	root := t.TempDir()
	receipt := approval.New("deployfix-check deploy", root, "compose",
		[]string{"docker", "compose", "up", "-d", "--build"}, time.Hour)
	raw, tokenPath := signedTestReceipt(t, receipt)
	if approval.Consume(raw, tokenPath, approval.Request{
		Action: "deployfix-check deploy", Target: root, Method: "compose",
		Argv: []string{"rm", "-rf", root},
	}, filepath.Join(t.TempDir(), "c")) {
		t.Fatal("a deploy receipt must not authorize a different command")
	}
}

func TestMalformedReceiptIsRejected(t *testing.T) {
	if approval.Match(`{"kind":"deployfix-mcp-approval"}`, "missing-token", approval.Request{}) {
		t.Fatal("an incomplete receipt must not authorize anything")
	}
}

func TestReceiptWithoutTokenBindingIsRejected(t *testing.T) {
	root := t.TempDir()
	argv := []string{"docker", "compose", "up", "-d", "--build"}
	receipt := approval.New("deployfix-check deploy", root, "compose", argv, time.Hour)
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(t.TempDir(), "test-deploy-key")
	if err := os.WriteFile(tokenPath, []byte(strings.Repeat("a1", 32)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if approval.Consume(string(raw), tokenPath, approval.Request{
		Action: "deployfix-check deploy", Target: root, Method: "compose", Argv: argv,
	}, filepath.Join(t.TempDir(), "d")) {
		t.Fatal("a receipt without token possession proof must be rejected")
	}
}

func TestWrongTokenFileIsRejected(t *testing.T) {
	root := t.TempDir()
	argv := []string{"docker", "compose", "up", "-d", "--build"}
	raw, _ := signedTestReceipt(t, approval.New("deployfix-check deploy", root, "compose",
		argv, time.Hour))
	wrongToken := filepath.Join(t.TempDir(), "wrong-test-deploy-key")
	if err := os.WriteFile(wrongToken, []byte(strings.Repeat("b2", 32)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if approval.Consume(raw, wrongToken, approval.Request{
		Action: "deployfix-check deploy", Target: root, Method: "compose", Argv: argv,
	}, filepath.Join(t.TempDir(), "e")) {
		t.Fatal("a receipt bound to another token file must be rejected")
	}
}

func TestReceiptRejectsRawTokenContentAsAPath(t *testing.T) {
	root := t.TempDir()
	argv := []string{"docker", "compose", "up", "-d", "--build"}
	receipt := approval.New("deployfix-check deploy", root, "compose", argv, time.Minute)
	token := strings.Repeat("a1", 32)
	raw, err := approval.Encode(receipt, token)
	if err != nil {
		t.Fatal(err)
	}
	if approval.Consume(raw, token, approval.Request{Action: receipt.Action,
		Target: root, Method: receipt.Method, Argv: argv},
		filepath.Join(t.TempDir(), "ledger")) {
		t.Fatal("raw token text must not be accepted in place of its file path")
	}
}

func TestLauncherReceiptIsBoundToExactLauncherArgv(t *testing.T) {
	root := t.TempDir()
	deployArgv := []string{"docker", "compose", "up", "-d", "--build"}
	deployReceipt := approval.New("deployfix-check deploy", root, "compose", deployArgv, time.Minute)
	tokenPath := filepath.Join(t.TempDir(), "test-deploy-key")
	token := strings.Repeat("a1", 32)
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	deployRaw, err := approval.Encode(deployReceipt, token)
	if err != nil {
		t.Fatal(err)
	}
	launcherArgv := []string{"python", filepath.Join(root, "approval_launcher.py")}
	launcherRaw, err := approval.LauncherReceipt(deployRaw, tokenPath, launcherArgv)
	if err != nil {
		t.Fatal(err)
	}
	launcherRaw, deployRaw, splitFound := strings.Cut(launcherRaw, "\n")
	if !splitFound {
		t.Fatal("launcher receipt must return both independently signed documents")
	}
	if !approval.MatchLauncherReceipt(launcherRaw, tokenPath, root, launcherArgv) {
		t.Fatal("exact launcher argv must match")
	}
	if !approval.MatchVerifiedLauncherReceipt(launcherRaw, root, launcherArgv) {
		t.Fatal("launcher-verified exact argv must match")
	}
	if approval.MatchLauncherReceipt(launcherRaw, tokenPath, root,
		[]string{"python", filepath.Join(root, "unapproved.py")}) {
		t.Fatal("a launcher receipt must not authorize another utility")
	}
	if approval.MatchVerifiedLauncherReceipt(launcherRaw, root,
		[]string{"python", filepath.Join(root, "unapproved.py")}) {
		t.Fatal("launcher-verified receipt must not authorize another utility")
	}
	if approval.MatchDeployReceipt(launcherRaw, tokenPath, root, deployArgv) {
		t.Fatal("a launcher receipt must not mint itself into deployment approval")
	}
}

func TestStagedReceiptIsExactAndSingleUse(t *testing.T) {
	root := t.TempDir()
	argv := []string{"docker", "compose", "up", "-d", "--build"}
	receipt := approval.New("deployfix-check deploy", root, "compose", argv, time.Minute)
	token := strings.Repeat("c3", 32)
	raw, err := approval.Encode(receipt, token)
	if err != nil {
		t.Fatal(err)
	}
	var staged approval.Receipt
	if err := json.Unmarshal([]byte(raw), &staged); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(t.TempDir(), "ledger")
	if !approval.ConsumeStaged(raw, staged.Proof, root, argv, ledger) {
		t.Fatal("the exact staged receipt must be consumed once")
	}
	if approval.ConsumeStaged(raw, staged.Proof, root, argv, ledger) {
		t.Fatal("a staged receipt must not be reusable")
	}
	if approval.ConsumeStaged(raw, staged.Proof, root,
		[]string{"rm", "-rf", root}, ledger) {
		t.Fatal("a staged receipt must not authorize another command")
	}
}
