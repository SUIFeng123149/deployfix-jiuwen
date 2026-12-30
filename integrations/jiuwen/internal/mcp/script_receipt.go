package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"deployfix/src/internal/tools"
)

const (
	scriptReceiptRootEnv  = "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_ROOT"
	scriptReceiptNonceEnv = "DEPLOYFIX_JIUWEN_SCRIPT_RECEIPT_NONCE"
	scriptReceiptMaxAgeS  = int64(3600)
)

type scriptReceiptFile struct {
	Nonce      string `json:"nonce"`
	Root       string `json:"root"`
	Session    string `json:"session"`
	Path       string `json:"path"`
	Stdout     string `json:"stdout"`
	ExitCode   int    `json:"exit_code"`
	Failed     bool   `json:"failed"`
	RecordedAt int64  `json:"recorded_at"`
	Sequence   uint64 `json:"sequence"`
}

type executionReceiptFile struct {
	Nonce      string `json:"nonce"`
	Root       string `json:"root"`
	Path       string `json:"path"`
	Stdout     string `json:"stdout"`
	ExitCode   int    `json:"exit_code"`
	Failed     bool   `json:"failed"`
	RecordedAt int64  `json:"recorded_at"`
	Sequence   uint64 `json:"sequence"`
}

type scriptReceiptStorageError struct {
	Root    string
	Storage string
	Nonce   bool
	Cause   error
}

func (err *scriptReceiptStorageError) Error() string {
	return err.Cause.Error()
}

func (err *scriptReceiptStorageError) Unwrap() error {
	return err.Cause
}

func canonicalProjectRoot(path string) string {
	path = strings.Trim(strings.TrimSpace(path), `"'`)
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = filepath.Clean(resolved)
	}
	if os.PathSeparator == '\\' {
		abs = strings.ToLower(abs)
	}
	return abs
}

func nowUnix() int64 { return time.Now().Unix() }

func scriptReceiptName(nonce string) string {
	return "receipt-" + strings.ToLower(strings.TrimSpace(nonce)) + ".json"
}

func scriptReceiptStorage(rootValue, storageValue, nonceValue string) (string, string, string, error) {
	root := canonicalProjectRoot(rootValue)
	if root == "" {
		return "", "", "", &scriptReceiptStorageError{
			Root: rootValue, Storage: storageValue, Cause: os.ErrNotExist,
		}
	}
	nonce := strings.TrimSpace(nonceValue)
	storage := canonicalProjectRoot(storageValue)
	if nonce == "" || storage == "" || !filepath.IsAbs(
		strings.Trim(strings.TrimSpace(storageValue), `"'`)) {
		return "", "", "", &scriptReceiptStorageError{
			Root: root, Storage: storage, Nonce: nonce != "",
			Cause: os.ErrNotExist,
		}
	}
	dir := filepath.Join(storage, "receipts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", "", &scriptReceiptStorageError{
			Root: root, Storage: storage, Nonce: true, Cause: err,
		}
	}
	return root, nonce, dir, nil
}

// rememberScriptReceipt stores the outcome of a directly reviewed project
// deploy.sh from the current bounded MCP client. It cannot approve execution.
func rememberScriptReceipt(pwd, storage, nonce string, ctx *tools.ToolContext) error {
	if ctx == nil || ctx.ScriptEvidence == nil ||
		ctx.ScriptEvidence.RecordedAt == 0 ||
		ctx.ScriptEvidence.Sequence < 1 {
		return nil
	}
	pwdRoot := canonicalProjectRoot(pwd)
	root, nonce, dir, err := scriptReceiptStorage(pwd, storage, nonce)
	if err != nil || pwdRoot == "" || pwdRoot != root {
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	script := canonicalProjectRoot(ctx.ScriptEvidence.Path)
	if !samePath(script, filepath.Join(root, "deploy.sh"), root) ||
		!isDeployScript(script, root) {
		return nil
	}
	payload, err := json.Marshal(scriptReceiptFile{
		Nonce: nonce, Root: root, Session: ctx.SessionID,
		Path: script, Stdout: ctx.ScriptEvidence.Stdout,
		ExitCode:   ctx.ScriptEvidence.ExitCode,
		Failed:     ctx.ScriptEvidence.NotFound,
		RecordedAt: ctx.ScriptEvidence.RecordedAt,
		Sequence:   ctx.ScriptEvidence.Sequence,
	})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".receipt-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err = tmp.Chmod(0o600); err == nil {
		_, err = tmp.Write(payload)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(dir, scriptReceiptName(nonce)))
}

// executedScriptEvidence returns the result stored by the exact ExecCommand
// invocation. No earlier or failed tool context can authorize verification.
func executedScriptEvidence(ctx *tools.ToolContext) *tools.ScriptEvidence {
	if ctx == nil || ctx.ScriptEvidence == nil ||
		ctx.ScriptEvidence.RecordedAt == 0 ||
		strings.TrimSpace(ctx.ScriptEvidence.Path) == "" ||
		ctx.ScriptEvidence.Sequence < 1 {
		return nil
	}
	evidence := *ctx.ScriptEvidence
	return &evidence
}

// rememberExecutionReceipt carries the exact tool outcome to the bounded
// workflow client. Only the workflow nonce is returned to the model; the
// exit code and output stay in this private store.
func rememberExecutionReceipt(root, storage, nonce string,
	evidence *tools.ScriptEvidence) (string, error) {
	if evidence == nil || evidence.RecordedAt == 0 ||
		evidence.Sequence < 1 {
		return "", nil
	}
	root = canonicalProjectRoot(root)
	if root == "" {
		return "", &scriptReceiptStorageError{
			Root: root, Storage: storage, Nonce: nonce != "",
			Cause: os.ErrNotExist,
		}
	}
	script := canonicalProjectRoot(evidence.Path)
	if !samePath(script, filepath.Join(root, "deploy.sh"), root) ||
		!isDeployScript(script, root) {
		return "", nil
	}
	nonce = strings.TrimSpace(nonce)
	storage = strings.Trim(strings.TrimSpace(storage), `"'`)
	if nonce == "" || storage == "" || !filepath.IsAbs(storage) {
		return "", &scriptReceiptStorageError{
			Root: root, Storage: storage, Nonce: nonce != "",
			Cause: os.ErrNotExist,
		}
	}
	dir := filepath.Join(canonicalProjectRoot(storage), "receipts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", &scriptReceiptStorageError{
			Root: root, Storage: storage, Nonce: true, Cause: err,
		}
	}
	payload, err := json.Marshal(executionReceiptFile{
		Nonce: nonce, Root: root,
		Path: script, Stdout: evidence.Stdout,
		ExitCode: evidence.ExitCode, Failed: evidence.NotFound,
		RecordedAt: evidence.RecordedAt, Sequence: evidence.Sequence,
	})
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".receipt-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err = tmp.Chmod(0o600); err == nil {
		_, err = tmp.Write(payload)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if err = os.Rename(tmpName,
		filepath.Join(dir, scriptReceiptName(nonce))); err != nil {
		return "", err
	}
	return nonce, nil
}

// readScriptReceipt returns only the success values protected by the current
// workflow nonce. Web-run and standalone verifier processes never share a
// process-global session id, so the nonce, root, and deploy.sh path are the
// identifying boundary.
func readScriptReceipt(rootValue, storageValue, nonceValue string) *tools.ScriptEvidence {
	root, nonce, dir, err := scriptReceiptStorage(rootValue, storageValue, nonceValue)
	if err != nil {
		return nil
	}
	payload, err := os.ReadFile(filepath.Join(dir, scriptReceiptName(nonce)))
	if err != nil {
		return nil
	}
	var receipt scriptReceiptFile
	if json.Unmarshal(payload, &receipt) != nil || receipt.Nonce != nonce ||
		canonicalProjectRoot(receipt.Root) != root ||
		!samePath(receipt.Path, filepath.Join(root, "deploy.sh"), root) ||
		!isDeployScript(receipt.Path, root) ||
		receipt.Sequence < 1 ||
		(!receipt.Failed && receipt.ExitCode != 0) ||
		receipt.RecordedAt < nowUnix()-scriptReceiptMaxAgeS ||
		receipt.RecordedAt > nowUnix()+60 {
		return nil
	}
	return &tools.ScriptEvidence{
		Path: receipt.Path, Stdout: receipt.Stdout,
		NotFound: receipt.Failed, ExitCode: receipt.ExitCode,
		RecordedAt: receipt.RecordedAt, Sequence: receipt.Sequence,
	}
}
