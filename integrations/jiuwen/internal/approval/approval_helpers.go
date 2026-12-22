package approval

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// DeploymentCommand returns the only deploy command a receipt can grant. Every
// compose file is explicit, so automatic override discovery cannot change what
// the user approved.
func DeploymentCommand(files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, errors.New("at least one compose file is required")
	}
	argv := []string{"docker", "compose"}
	for _, file := range files {
		abs, err := filepath.Abs(strings.TrimSpace(file))
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(abs)
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("approval compose file does not exist")
		}
		argv = append(argv, "-f", filepath.Clean(abs))
	}
	return append(argv, "up", "-d", "--build"), nil
}

// ComposeFiles returns the exact primary + supported override file set.
func ComposeFiles(target string) ([]string, error) {
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return nil, errors.New("project must be an existing directory")
	}
	primary := ""
	for _, name := range []string{"docker-compose.yml", "compose.yaml"} {
		path := filepath.Join(target, name)
		if fileInfo, statErr := os.Stat(path); statErr == nil && fileInfo.Mode().IsRegular() {
			primary = path
			break
		}
	}
	if primary == "" {
		return nil, errors.New("project must contain docker-compose.yml or compose.yaml")
	}
	files := []string{primary}
	for _, name := range []string{
		"docker-compose.override.yml", "docker-compose.override.yaml",
		"compose.override.yml", "compose.override.yaml",
	} {
		path := filepath.Join(target, name)
		if fileInfo, statErr := os.Stat(path); statErr == nil && fileInfo.Mode().IsRegular() {
			files = append(files, path)
		}
	}
	return files, nil
}

// NewDeployReceipt makes an explicit one-use receipt for one project.
func NewDeployReceipt(target string) (Receipt, error) {
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return Receipt{}, errors.New("project must be an existing directory")
	}
	composeFound := false
	for _, name := range []string{"docker-compose.yml", "compose.yaml"} {
		if info, err := os.Stat(filepath.Join(target, name)); err == nil && info.Mode().IsRegular() {
			composeFound = true
			break
		}
	}
	if !composeFound {
		return Receipt{}, errors.New("project must contain docker-compose.yml or compose.yaml")
	}
	files, err := ComposeFiles(target)
	if err != nil {
		return Receipt{}, err
	}
	argv, err := DeploymentCommand(files)
	if err != nil {
		return Receipt{}, err
	}
	receipt := New("deployfix-check deploy", target, "compose", argv, 5*time.Minute)
	return receipt, validatePending(receipt)
}

// StagedReceiptPath stores a deployment receipt for the proof-session issuer.
// It never stores a key, and a later issuance turns it into a fixed cache file.
func StagedReceiptPath(tokenPath string) string {
	tokenPath = canonicalPath(tokenPath)
	if strings.HasSuffix(strings.ToLower(tokenPath), ".test-token") {
		return tokenPath + ".approval-spec.json"
	}
	return filepath.Join(filepath.Dir(tokenPath), "approval-spec.json")
}

func StagedProofPath(tokenPath string) string {
	tokenPath = canonicalPath(tokenPath)
	if strings.HasSuffix(strings.ToLower(tokenPath), ".test-token") {
		return tokenPath + ".approval-proof.json"
	}
	return filepath.Join(filepath.Dir(tokenPath), "approval-proof.json")
}

func StagedLauncherPath(tokenPath string) string {
	tokenPath = canonicalPath(tokenPath)
	if strings.HasSuffix(strings.ToLower(tokenPath), ".test-token") {
		return tokenPath + ".approval-launcher.json"
	}
	return filepath.Join(filepath.Dir(tokenPath), "approval-launcher.json")
}

// MatchDeployReceipt proves the exact receipt without spending it.
func MatchDeployReceipt(raw, tokenPath, target string, argv []string) bool {
	return Match(raw, tokenPath, Request{
		Action: "deployfix-check deploy", Target: target,
		Method: "compose", Argv: argv,
	})
}

func MatchLauncherReceipt(raw, tokenPath, target string, argv []string) bool {
	return Match(raw, tokenPath, Request{Action: "deployfix-check deploy", Target: target,
		Method: "exec", Argv: argv})
}

// MatchVerifiedLauncherReceipt applies the same exact argv check to a receipt
// that the standalone launcher has already verified and handed to its child.
func MatchVerifiedLauncherReceipt(raw, target string, argv []string) bool {
	var receipt Receipt
	if json.Unmarshal([]byte(raw), &receipt) != nil {
		return false
	}
	return matchDecoded(receipt, Request{Action: "deployfix-check deploy", Target: target,
		Method: "exec", Argv: argv})
}

// AuthorizeDeploy resolves the current compose set, requires exact equality
// with the signed explicit-file argv, then consumes it across processes.
func AuthorizeDeploy(raw, tokenPath, target, ledger string, argv []string) bool {
	files, err := ComposeFiles(target)
	if err != nil {
		return false
	}
	expected, err := DeploymentCommand(files)
	if err != nil {
		return false
	}
	if !reflect.DeepEqual(argv, expected) {
		return false
	}
	request := Request{Action: "deployfix-check deploy", Target: target,
		Method: "compose", Argv: argv}
	if !Match(raw, tokenPath, request) {
		return false
	}
	var receipt Receipt
	if json.Unmarshal([]byte(raw), &receipt) != nil ||
		!reflect.DeepEqual(receipt.Argv, expected) {
		return false
	}
	return Consume(raw, tokenPath, request, ledger)
}
