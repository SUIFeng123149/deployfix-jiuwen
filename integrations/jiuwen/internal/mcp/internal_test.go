package mcp

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/tools"
)

func TestResolveProjectDeployScriptHandlesWindowsDirectoryAlias(t *testing.T) {
	root := t.TempDir()
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "deploy.sh")
	if err := os.WriteFile(script, []byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved, ok := resolveProjectDeployScript(
		filepath.Join(root, "deploy.sh"), root, canonical)
	if !ok || !filepath.IsAbs(resolved) {
		t.Fatalf("deploy script did not resolve: root=%q canonical=%q path=%q ok=%v",
			root, canonical, resolved, ok)
	}
	if _, err := os.Lstat(resolved); err != nil {
		t.Fatalf("resolved deploy script is not directly inspectable: %v", err)
	}
}

func TestSamePathHandlesQuotedPathAfterDirectoryResolution(t *testing.T) {
	root := t.TempDir()
	if canonical, err := filepath.EvalSymlinks(root); err == nil {
		root = canonical
	}
	script := filepath.Join(root, "deploy.sh")
	if !samePath(`"`+script+`"`, script, root) {
		t.Fatal("quoted resolved script path must match the project script path")
	}
}

func TestDeployScriptOriginRootBinding(t *testing.T) {
	root := t.TempDir()
	if canonical, err := filepath.EvalSymlinks(root); err == nil {
		root = canonical
	}
	script := filepath.Join(root, "deploy.sh")
	if err := os.WriteFile(script, []byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved, ok := resolveRelativeProjectScript("deploy.sh", root)
	if !ok || !filepath.IsAbs(resolved) {
		t.Fatalf("relative deploy script did not resolve: path=%q ok=%v", resolved, ok)
	}
}

func TestResolvedDeployScriptPathIsBoundToRelativeOrigin(t *testing.T) {
	root := t.TempDir()
	if canonical, err := filepath.EvalSymlinks(root); err == nil {
		root = canonical
	}
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"),
		[]byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !deployScriptMatchesResolved("sh", "deploy.sh", "deploy.sh", root) {
		t.Fatal("resolved deploy.sh did not match its project-relative origin")
	}
	analysis, err := sandbox.AnalyzeCommandRoots(
		sandbox.AnalyzerDeps{Platform: func() string { return "windows" }},
		[]string{"sh", "deploy.sh"}, []string{root})
	if err != nil || analysis == nil || analysis.Danger {
		t.Fatalf("project deploy script analysis failed: analysis=%+v err=%v", analysis, err)
	}
}

func TestReviewedDeployApprovalRequestFromExecutor(t *testing.T) {
	root := t.TempDir()
	if canonical, err := filepath.EvalSymlinks(root); err == nil {
		root = canonical
	}
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"),
		[]byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		WriteGateEnv: "1", UnattendedEnv: "1", ConfirmationContextEnv: root,
	}
	approve := ConfirmReviewedAction(func(name string) string { return env[name] })
	request := tools.ApprovalRequest{
		Kind: "command", Tier: 0,
		Command:       `'C:\Program Files\Git\usr\bin\sh.exe' deploy.sh`,
		OriginCommand: `C:\Program Files\Git\usr\bin\sh.exe deploy.sh`,
		OriginArgv:    []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"},
	}
	if !approve(request) {
		t.Fatal("exact project deploy script must be approved")
	}
}

func TestReviewedDeployApprovalRequestFromReader(t *testing.T) {
	root := t.TempDir()
	if canonical, err := filepath.EvalSymlinks(root); err == nil {
		root = canonical
	}
	script := filepath.Join(root, "deploy.sh")
	if err := os.WriteFile(script, []byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		WriteGateEnv: "1", UnattendedEnv: "1", ConfirmationContextEnv: root,
	}
	approve := ConfirmReviewedAction(func(name string) string { return env[name] })
	diagnostic := tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `'C:\Program Files\Git\usr\bin\sh.exe' deploy.sh`,
		OriginCommand: `C:\Program Files\Git\bin\sh.exe deploy.sh`,
		OriginArgv:    []string{`C:\Program Files\Git\bin\sh.exe`, "deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"},
	}
	status := deployScriptPolicyStatus(func(string) string { return root }, root, diagnostic)
	if status != "ok" {
		t.Fatalf("reader deploy script policy failed at %s", status)
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"C:\Program Files\Git\usr\bin\sh.exe" deploy.sh`,
		OriginCommand: "sh deploy.sh",
		OriginArgv:    []string{"sh", "deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"},
	}) {
		t.Fatal("reader-only shorthand must not be project-bound")
	}
	reader := tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `'C:\Program Files\Git\usr\bin\sh.exe' deploy.sh`,
		OriginCommand: `C:\Program Files\Git\bin\sh.exe deploy.sh`,
		OriginArgv:    []string{`C:\Program Files\Git\bin\sh.exe`, "deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"},
	}
	status = deployScriptPolicyStatus(func(string) string { return root }, root, reader)
	if status != "ok" {
		t.Fatalf("reader with concrete origin failed at %s: %+v", status, reader)
	}
	if !approve(reader) {
		t.Fatal("reviewed project deploy script from reader must be approved")
	}
	if !approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `"C:\Program Files\Git\usr\bin\sh.exe" ` + script,
		OriginCommand: "sh deploy.sh",
		OriginArgv:    []string{"sh", "deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, script},
	}) {
		t.Fatal("short sh with absolute project script must bind to the project")
	}
}

func TestReviewedProjectScriptRejectsMixedProjectBinding(t *testing.T) {
	root := t.TempDir()
	if canonical, err := filepath.EvalSymlinks(root); err == nil {
		root = canonical
	}
	outside := t.TempDir()
	if canonical, err := filepath.EvalSymlinks(outside); err == nil {
		outside = canonical
	}
	for _, where := range []string{root, outside} {
		if err := os.WriteFile(filepath.Join(where, "deploy.sh"),
			[]byte("exit 0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{
		WriteGateEnv: "1", UnattendedEnv: "1", ConfirmationContextEnv: root,
	}
	approve := ConfirmReviewedAction(func(name string) string { return env[name] })
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       `'C:\Program Files\Git\usr\bin\sh.exe' deploy.sh`,
		OriginCommand: "sh deploy.sh",
		OriginArgv:    []string{"sh", "deploy.sh"},
		ResolvedArgv:  []string{`C:\Program Files\Git\usr\bin\sh.exe`, "deploy.sh"},
	}) {
		t.Fatal("reader-only shorthand with quotations must not be project-bound")
	}
	if approve(tools.ApprovalRequest{
		Kind: "command", Tier: 2,
		Command:       "sh deploy.sh",
		OriginCommand: "sh deploy.sh",
		OriginArgv:    []string{"sh", "deploy.sh"},
		ResolvedArgv:  []string{"sh", filepath.Join(outside, "deploy.sh")},
	}) {
		t.Fatal("root-bound relative origin must not resolve into another directory")
	}
}
