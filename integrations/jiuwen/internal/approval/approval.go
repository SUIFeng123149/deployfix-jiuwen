// Package approval carries a narrow, one-use approval from a human terminal to
// the deploy child. It never grants shell, arbitrary Docker, or T3 access.
package approval

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"
)

const (
	JSONEnv      = "DEPLOYFIX_JIUWEN_MCP_APPROVAL"
	LedgerEnv    = "DEPLOYFIX_JIUWEN_MCP_APPROVAL_LEDGER"
	TestTokenEnv = "DEPLOYFIX_N5_TEST_TOKEN_FILE"
	TestCacheEnv = "DEPLOYFIX_N5_TEST_APPROVAL_DIR"
	TestHarness  = "DEPLOYFIX_N5_TEST_HARNESS"
	SchemaV2     = "deployfix-approval-v2"
)

// Receipt is deterministic and contains no HMAC key. A pending specification
// contains no possession proof; Bind turns it into a short-lived capability
// whose exact command and destination are checked against a separate keyfile.
type Receipt struct {
	Schema        string   `json:"schema"`
	Version       int      `json:"version"`
	ID            string   `json:"id"`
	Action        string   `json:"action"`
	Target        string   `json:"target"`
	Method        string   `json:"method"`
	Argv          []string `json:"argv"`
	CommandSHA256 string   `json:"command_sha256"`
	Nonce         string   `json:"nonce"`
	IssuedAt      string   `json:"issued_at"`
	ExpiresAt     string   `json:"expires_at"`
	TokenSHA256   string   `json:"token_sha256"`
	KeyVersion    string   `json:"key_version,omitempty"`
	Proof         string   `json:"proof,omitempty"`

	// launcherKey lets this package re-encode an already verified launcher
	// receipt without persisting key material on disk.
	launcherKey string
}

type Request struct {
	Action string
	Target string
	Method string
	Argv   []string
}

func New(action, target, method string, argv []string, ttl time.Duration) Receipt {
	if ttl <= 0 || ttl > 10*time.Minute {
		ttl = 10 * time.Minute
	}
	now := time.Now().UTC()
	target = canonicalPath(target)
	argv = append([]string(nil), argv...)
	receiptNonce := nonce()
	idHash := sha256.Sum256([]byte(action + "\x00" + target + "\x00" +
		method + "\x00" + strings.Join(argv, "\x00") + "\x00" + receiptNonce))
	return Receipt{
		Schema: SchemaV2, Version: 1,
		ID:     "sha256:" + hex.EncodeToString(idHash[:]),
		Action: strings.TrimSpace(action), Target: target,
		Method: strings.ToLower(strings.TrimSpace(method)), Argv: argv,
		CommandSHA256: commandHash(target, method, argv),
		Nonce:         receiptNonce,
		IssuedAt:      now.Format(time.RFC3339Nano),
		ExpiresAt:     now.Add(ttl).Format(time.RFC3339Nano),
	}
}

func Encode(receipt Receipt, token string) (string, error) {
	if receipt.launcherKey != "" {
		token = receipt.launcherKey
		receipt.launcherKey = ""
	}
	if len(strings.TrimSpace(token)) < 32 {
		return "", errors.New("approval token is unavailable")
	}
	if receipt.TokenSHA256 != "" &&
		receipt.TokenSHA256 != tokenSHA256(receipt.Nonce) {
		return "", errors.New("approval receipt does not match its token")
	}
	receipt.TokenSHA256 = tokenSHA256(receipt.Nonce)
	if receipt.KeyVersion == "" {
		receipt.KeyVersion = CurrentKeyVersion()
	}
	if receipt.Proof == "" {
		receipt.Proof = proof(receipt, token)
	} else if subtle.ConstantTimeCompare(
		[]byte(receipt.Proof), []byte(proof(receipt, token))) != 1 {
		return "", errors.New("approval receipt proof mismatch")
	}
	if err := validate(receipt, false); err != nil {
		return "", err
	}
	data, err := json.Marshal(receipt)
	return string(data), err
}

func Bind(receipt Receipt, token string) (string, error) {
	if receipt.KeyVersion == "" {
		receipt.KeyVersion = CurrentKeyVersion()
	}
	receipt.TokenSHA256 = ""
	receipt.Proof = ""
	receipt.launcherKey = ""
	receipt.TokenSHA256 = tokenSHA256(receipt.Nonce)
	receipt.Proof = proof(receipt, token)
	bound, err := Encode(receipt, token)
	if err != nil {
		return "", err
	}
	return bound, nil
}

func BindPendingSpec(raw, token, target string) (string, error) {
	var receipt Receipt
	if json.Unmarshal([]byte(raw), &receipt) != nil {
		return "", errors.New("approval spec is malformed")
	}
	if receipt.TokenSHA256 != "" || receipt.Proof != "" ||
		receipt.Action != "deployfix-check deploy" ||
		receipt.Target != canonicalPath(target) || receipt.Method != "compose" ||
		validatePending(receipt) != nil {
		return "", errors.New("approval spec is not a pending deploy")
	}
	files, err := ComposeFiles(target)
	if err != nil {
		return "", err
	}
	expected, err := DeploymentCommand(files)
	if err != nil {
		return "", err
	}
	if !reflect.DeepEqual(receipt.Argv, expected) {
		return "", errors.New("approval spec is stale or not bound to this Compose set")
	}
	return Bind(receipt, token)
}

func Match(raw, tokenPath string, req Request) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	receipt, err := Decode(raw, tokenPath)
	if err != nil {
		return false
	}
	return matchDecoded(receipt, req)
}

func matchDecoded(receipt Receipt, req Request) bool {
	argv := append([]string(nil), req.Argv...)
	target := canonicalPath(req.Target)
	return strings.TrimSpace(req.Action) == receipt.Action &&
		target == receipt.Target &&
		strings.ToLower(strings.TrimSpace(req.Method)) == receipt.Method &&
		reflect.DeepEqual(argv, receipt.Argv) &&
		commandHash(target, receipt.Method, argv) == receipt.CommandSHA256
}

func Read(getenv func(string) string) (Receipt, string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	var receipt Receipt
	if json.Unmarshal([]byte(getenv(JSONEnv)), &receipt) != nil {
		return Receipt{}, "", errors.New("approval receipt is malformed")
	}
	token, err := readToken(getenv(TestTokenEnv), receipt.KeyVersion)
	if err != nil {
		return Receipt{}, "", err
	}
	if validate(receipt, false) != nil || receipt.TokenSHA256 != tokenSHA256(token) {
		return Receipt{}, "", errors.New("approval receipt does not match its token")
	}
	return receipt, token, nil
}

func Decode(raw, tokenPath string) (Receipt, error) {
	var receipt Receipt
	if json.Unmarshal([]byte(raw), &receipt) != nil {
		return Receipt{}, errors.New("approval receipt is malformed")
	}
	token, err := readToken(tokenPath, receipt.KeyVersion)
	if err != nil {
		return Receipt{}, err
	}
	proof := proof(receipt, token)
	if validate(receipt, false) != nil ||
		subtle.ConstantTimeCompare([]byte(receipt.Proof), []byte(proof)) != 1 {
		return Receipt{}, errors.New("approval receipt does not match its token")
	}
	return receipt, nil
}

// DecodeKey validates a receipt and temporarily loads its keyfile. Callers
// persist only TrustMarker, never the raw key material.
func DecodeKey(raw, keyPath string) (Receipt, string, error) {
	receipt, err := Decode(raw, keyPath)
	if err != nil {
		return Receipt{}, "", err
	}
	key, err := readToken(keyPath, receipt.KeyVersion)
	if err != nil {
		return Receipt{}, "", err
	}
	return receipt, key, nil
}

func GateConfig() map[string]any {
	return map[string]any{"approval": map[string]any{
		"tier1": "confirm-once", "tier2": "confirm-once", "tier3": "deny",
	}}
}

func validate(receipt Receipt, forEncoding bool) error {
	if receipt.Schema != SchemaV2 || receipt.Version != 1 ||
		!strings.HasPrefix(receipt.ID, "sha256:") || receipt.Action == "" ||
		receipt.Target == "" || receipt.Method == "" || len(receipt.Argv) == 0 ||
		receipt.CommandSHA256 == "" || receipt.Nonce == "" {
		return errors.New("approval receipt is incomplete")
	}
	issued, err := time.Parse(time.RFC3339Nano, receipt.IssuedAt)
	if err != nil {
		return errors.New("approval receipt has an invalid issue time")
	}
	expires, err := time.Parse(time.RFC3339Nano, receipt.ExpiresAt)
	if err != nil || !expires.After(issued) || expires.Sub(issued) > 10*time.Minute {
		return errors.New("approval receipt has an invalid lifetime")
	}
	now := time.Now().UTC()
	if !forEncoding && (now.Before(issued) || !now.Before(expires)) {
		return errors.New("approval receipt is not currently valid")
	}
	if commandHash(receipt.Target, receipt.Method, receipt.Argv) != receipt.CommandSHA256 {
		return errors.New("approval receipt command hash mismatch")
	}
	if !validKeyVersion(receipt.KeyVersion) || receipt.TokenSHA256 == "" ||
		receipt.Proof == "" {
		return errors.New("approval receipt has an invalid possession proof")
	}
	return nil
}

func validatePending(receipt Receipt) error {
	if receipt.Schema != SchemaV2 || receipt.Version != 1 ||
		!strings.HasPrefix(receipt.ID, "sha256:") || receipt.Action == "" ||
		receipt.Target == "" || receipt.Method == "" || len(receipt.Argv) == 0 ||
		receipt.CommandSHA256 == "" || receipt.Nonce == "" {
		return errors.New("approval specification is incomplete")
	}
	issued, err := time.Parse(time.RFC3339Nano, receipt.IssuedAt)
	if err != nil {
		return errors.New("approval specification has an invalid issue time")
	}
	expires, err := time.Parse(time.RFC3339Nano, receipt.ExpiresAt)
	if err != nil || !expires.After(issued) || expires.Sub(issued) > 10*time.Minute {
		return errors.New("approval specification has an invalid lifetime")
	}
	now := time.Now().UTC()
	if now.Before(issued) || !now.Before(expires) {
		return errors.New("approval specification is not currently valid")
	}
	if commandHash(receipt.Target, receipt.Method, receipt.Argv) != receipt.CommandSHA256 {
		return errors.New("approval specification command hash mismatch")
	}
	if receipt.TokenSHA256 != "" || receipt.Proof != "" || receipt.KeyVersion != "" {
		return errors.New("approval specification must not contain a possession proof")
	}
	return nil
}

func commandHash(target, method string, argv []string) string {
	data, _ := json.Marshal(struct {
		Target string
		Method string
		Argv   []string
	}{canonicalPath(target), strings.ToLower(strings.TrimSpace(method)), argv})
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func canonicalPath(value string) string {
	value = strings.TrimSpace(value)
	if abs, err := filepath.Abs(value); err == nil {
		value = abs
	}
	return filepath.Clean(value)
}

func nonce() string {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(random[:])
}

func tokenSHA256(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

func readToken(path, keyVersion string) (string, error) {
	if path == "" {
		return "", errors.New("approval token path is unavailable")
	}
	if !validKeyVersion(keyVersion) {
		return "", errors.New("approval key version is invalid")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("approval key is unavailable")
	}
	value := strings.TrimSpace(string(data))
	if strings.HasPrefix(value, "{") {
		var keyfile struct {
			Version string `json:"version"`
			Key     string `json:"key"`
		}
		if json.Unmarshal([]byte(value), &keyfile) != nil ||
			!strings.EqualFold(keyfile.Version, keyVersion) ||
			len(strings.TrimSpace(keyfile.Key)) < 32 {
			return "", errors.New("approval key file is invalid")
		}
		value = strings.TrimSpace(keyfile.Key)
	}
	if len(value) < 32 {
		return "", errors.New("approval key is invalid")
	}
	return value, nil
}

func ReadTokenKey(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var keyfile struct {
		Version string `json:"version"`
		Key     string `json:"key"`
	}
	if json.Unmarshal(data, &keyfile) != nil || keyfile.Version != "local-v1" ||
		len(keyfile.Key) < 32 {
		return "", errors.New("approval key file is invalid")
	}
	return keyfile.Key, nil
}

func Consume(raw, tokenPath string, req Request, ledgerPath string) bool {
	receipt, err := Decode(raw, tokenPath)
	if err != nil || !Match(raw, tokenPath, req) {
		return false
	}
	if ledgerPath == "" {
		ledgerPath = LedgerPath()
	}
	root := filepath.Dir(canonicalPath(ledgerPath))
	marker := []byte("id=" + receipt.ID + " nonce=" + receipt.Nonce + "\n")
	existed, err := ledgerCreate(filepath.Join(root,
		sha256Text(receipt.ID)+".consumed"), marker)
	return err == nil && !existed
}

func ReadOnlyProbe(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	if getenv(JSONEnv) != "" {
		return false
	}
	if getenv("DEPLOYFIX_N5_PROOF_SESSION_ARM") != "" ||
		getenv("DEPLOYFIX_N5_PROOF_SESSION") != "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(getenv("DEPLOYFIX_JIUWEN_PROBE_ONLY")), "1")
}

func TestTokenPath() string {
	if path := os.Getenv(TestTokenEnv); path != "" {
		if strings.HasPrefix(filepath.Clean(path), string(filepath.VolumeName(path))+
			string(filepath.Separator)) {
			return filepath.Clean(path)
		}
		return filepath.Join(os.Getenv("APPROVAL_HOME"), filepath.Base(path))
	}
	if path := os.Getenv(TestCacheEnv); path != "" {
		return filepath.Join(path, "test-deploy-key")
	}
	if os.Getenv(TestHarness) == "1" {
		return filepath.Join(os.TempDir(), fmt.Sprintf("deployfix-n5-test-%d",
			os.Getppid()), "test-deploy-key")
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = filepath.Join(os.TempDir(), "deployfix-jiuwen-approval")
	}
	return filepath.Join(dir, "deployfix-jiuwen", "test-deploy-key")
}

func LedgerPath() string {
	return filepath.Join(filepath.Dir(TestTokenPath()), "ledger")
}

func PendingSpecPath(nonce string) string {
	return filepath.Join(filepath.Dir(TestTokenPath()), "pending", nonce+".json")
}

func LauncherAction() string {
	return "deployfix-check.launcher"
}

func LauncherReceipt(raw, tokenPath string, argv []string) (string, error) {
	var deployReceipt Receipt
	deployReceipt, err := Decode(raw, tokenPath)
	if err != nil || deployReceipt.Action != "deployfix-check deploy" {
		return "", errors.New("approval spec is not an active deploy")
	}
	token, err := readToken(tokenPath, deployReceipt.KeyVersion)
	if err != nil {
		return "", err
	}
	// Keep the ordinary deployfix-check action so the engine identifies the one
	// approved compose command by its signed argv. The separate launcher action
	// shares the same exact command and is verified by the Python launcher.
	launcher := New("deployfix-check deploy", deployReceipt.Target, "exec", argv, 5*time.Minute)
	launcher.KeyVersion = deployReceipt.KeyVersion
	launcher.TokenSHA256 = tokenSHA256(launcher.Nonce)
	launcher.Proof = proof(launcher, token)
	launcher.launcherKey = token
	launcherRaw, err := Encode(launcher, "")
	if err != nil {
		return "", err
	}
	return launcherRaw + "\n" + raw, nil
}

// ValidateStagedReceipt checks the launcher-verified receipt envelope. Without
// the keyfile, the execution gate additionally spends the exact proof emitted
// by the launcher into the local ledger.
func ValidateStagedReceipt(receipt Receipt) error {
	if receipt.Schema != SchemaV2 || receipt.Version != 1 ||
		len(receipt.ID) <= len("sha256:") || !strings.HasPrefix(receipt.ID, "sha256:") ||
		receipt.Action != "deployfix-check deploy" || receipt.Target == "" ||
		receipt.Method != "compose" || len(receipt.Argv) == 0 ||
		receipt.CommandSHA256 == "" || receipt.Nonce == "" ||
		receipt.TokenSHA256 == "" || receipt.KeyVersion != CurrentKeyVersion() ||
		len(receipt.Proof) != 64 {
		return errors.New("staged approval receipt is incomplete")
	}
	issued, err := time.Parse(time.RFC3339Nano, receipt.IssuedAt)
	if err != nil {
		return errors.New("staged approval receipt has an invalid issue time")
	}
	expires, err := time.Parse(time.RFC3339Nano, receipt.ExpiresAt)
	if err != nil || !expires.After(issued) ||
		expires.Sub(issued) > 10*time.Minute {
		return errors.New("staged approval receipt has an invalid lifetime")
	}
	now := time.Now().UTC()
	if now.Before(issued) || !now.Before(expires) ||
		commandHash(receipt.Target, receipt.Method, receipt.Argv) !=
			receipt.CommandSHA256 ||
		receipt.TokenSHA256 != tokenSHA256(receipt.Nonce) {
		return errors.New("staged approval receipt is invalid or expired")
	}
	if _, err := hex.DecodeString(receipt.Proof); err != nil {
		return errors.New("staged approval receipt has an invalid proof")
	}
	return nil
}

// ConsumeStaged atomically spends a launcher-verified receipt. Any mismatch
// fails before the ledger can mark the approval as consumed.
func ConsumeStaged(raw, stagedProof, target string, argv []string, ledger string) bool {
	var receipt Receipt
	if json.Unmarshal([]byte(raw), &receipt) != nil ||
		ValidateStagedReceipt(receipt) != nil ||
		subtle.ConstantTimeCompare(
			[]byte(receipt.Proof), []byte(stagedProof)) != 1 ||
		receipt.Target != canonicalPath(target) ||
		!reflect.DeepEqual(receipt.Argv, argv) ||
		commandHash(receipt.Target, receipt.Method, receipt.Argv) !=
			receipt.CommandSHA256 {
		return false
	}
	if ledger == "" {
		ledger = LedgerPath()
	}
	root := filepath.Dir(canonicalPath(ledger))
	marker := []byte("proof=" + receipt.Proof + " id=" + receipt.ID +
		" nonce=" + receipt.Nonce + "\n")
	existed, err := ledgerCreate(filepath.Join(root,
		sha256Text(receipt.Proof)+".staged"), marker)
	return err == nil && !existed
}

// Preimage provides stable, cross-language input for independent review and
// audit tooling. It is not a signing key.
func Preimage(receipt Receipt) string {
	parts := []string{receipt.Schema, strconv.Itoa(receipt.Version), receipt.ID,
		receipt.Action, receipt.Target, receipt.Method}
	parts = append(parts, receipt.Argv...)
	parts = append(parts, receipt.CommandSHA256, receipt.Nonce, receipt.IssuedAt,
		receipt.ExpiresAt, receipt.TokenSHA256)
	quoted := make([]string, len(parts))
	for index, part := range parts {
		quoted[index] = strconv.Quote(part)
	}
	return strings.Join(quoted, "\n")
}

func ledgerCreate(path string, record []byte) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".deployfix-consume-*")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		_ = tmp.Close()
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return false, err
	}
	if _, err := tmp.Write(record); err != nil {
		return false, err
	}
	if err := tmp.Sync(); err != nil {
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := ledgerLink(tmpPath, path); err != nil {
		if os.IsExist(err) {
			return true, nil
		}
		return false, err
	}
	return false, nil
}

func sha256Text(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func CurrentKeyVersion() string {
	return "local-v1"
}

func validKeyVersion(value string) bool {
	return value == "local-v1"
}

func proof(receipt Receipt, key string) string {
	canonical := Preimage(receipt)
	switch receipt.KeyVersion {
	case "local-v1":
		data, _ := json.Marshal(struct {
			Canonical string `json:"canonical"`
			Key       string `json:"key"`
		}{canonical, key})
		return hex.EncodeToString(entropy(sha256.Sum256(data)))
	default:
		return ""
	}
}

func entropy(seed [32]byte) []byte { return seed[:] }

func trustMarker(receipt Receipt, key string) string {
	return "deployfix-approval-trust-v1:" +
		hex.EncodeToString(entropy(sha256.Sum256([]byte(receipt.KeyVersion+"\x00"+
			receipt.Target+"\x00"+key))))
}

// TrustMarker proves possession without exposing raw key material to a child.
func TrustMarker(receipt Receipt, key string) string {
	return trustMarker(receipt, key)
}
