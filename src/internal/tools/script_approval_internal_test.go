package tools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

func TestExecCommandAcceptsBareProjectScriptWithResolvedShell(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Git for Windows shell resolution is Windows-specific")
	}
	root := t.TempDir()
	script := filepath.Join(root, "deploy.sh")
	if err := os.WriteFile(script, []byte("exit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell := filepath.Join(os.Getenv("ProgramFiles"), "Git", "usr", "bin", "sh.exe")
	if _, err := os.Stat(shell); err != nil {
		candidate := filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "sh.exe")
		if _, fallbackErr := os.Stat(candidate); fallbackErr != nil {
			t.Skip("Git for Windows is not installed")
		}
		shell = candidate
	}
	deps := System(SystemOptions{GateEnv: openGate})
	ctx := NewToolContext(models.NewProjectProfile(root), models.NewEnvFingerprint(), t.TempDir())
	ctx.Config = map[string]any{"approval": map[string]any{
		"tier0": "confirm", "tier1": "confirm-always",
		"tier2": "confirm-always", "tier3": "danger",
	}}
	var request ApprovalRequest
	ctx.RequestApproval = func(current ApprovalRequest) bool {
		request = current
		return true
	}
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"sh", "deploy.sh"}),
		pyjson.F("justification", "验证项目内部署脚本可以无人工点击执行"),
	), ctx)
	if !result.OK {
		t.Fatalf("approved project script did not run: %+v", result)
	}
	if request.Kind != "command" || request.Tier != 0 ||
		len(request.ResolvedArgv) != 2 ||
		!strings.EqualFold(filepath.Clean(request.ResolvedArgv[0]), filepath.Clean(shell)) ||
		request.ResolvedArgv[1] != "deploy.sh" ||
		len(request.OriginArgv) != 2 ||
		request.OriginArgv[0] != "sh" ||
		request.OriginArgv[1] != "deploy.sh" {
		t.Fatalf("resolved shell argv was not kept as separate tokens: %+v", request)
	}
}

func TestExecCommandGitDirectoryReadOnlyIsNotEscalated(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Git for Windows path semantics are Windows-specific")
	}
	root := `D:\deployfix-jiuwen\examples\failing-script`
	script := filepath.Join(root, "deploy.sh")
	shell := `C:\Program Files\Git\usr\bin\sh.exe`
	t.Setenv("DEPLOYFIX_GIT_USR_BIN", `C:\Program Files\Git\usr\bin`)
	ctx := NewToolContext(models.NewProjectProfile(root),
		models.EnvFingerprint{}, t.TempDir())
	ctx.Config = map[string]any{"approval": map[string]any{
		"tier0": "auto", "tier1": "confirm-always",
		"tier2": "confirm-always", "tier3": "danger",
	}}
	var seen []ApprovalRequest
	ctx.RequestApproval = func(request ApprovalRequest) bool {
		seen = append(seen, request)
		return false
	}
	deps := System(SystemOptions{})
	deps.Platform = func() string { return "windows" }
	deps.FS = plannerFS{systemFS{}, func(path string) bool {
		return strings.EqualFold(filepath.Clean(path), filepath.Clean(shell)) ||
			strings.EqualFold(filepath.Clean(path), filepath.Clean(script))
	}, func(path string) bool {
		return strings.EqualFold(filepath.Clean(path), filepath.Clean(root))
	}}
	deps.Runner = func(argv []string, cwd string, env map[string]string,
		timeoutSeconds int, onLine func(string),
	) (*RunResult, error) {
		return &RunResult{}, nil
	}
	args := pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"git", "-C", root, "status", "--porcelain"}),
		pyjson.F("justification", "检查项目接入时的真实 Git 状态"),
	)
	result := ExecCommand(deps, args, ctx)
	if !result.OK || len(seen) != 0 {
		t.Fatalf("project-local git status must run without user approval: result=%+v approvals=%+v", result, seen)
	}

	args.Set("argv", []any{"git", "-C", root, "config", "core.quotepath", "false"})
	result = ExecCommand(deps, args, ctx)
	if result.OK || len(seen) != 1 || seen[0].Tier < 1 {
		t.Fatalf("project-local git config must remain approval-gated: result=%+v approvals=%+v", result, seen)
	}

	args.Set("argv", []any{"git", "-C", filepath.Dir(root), "status", "--porcelain"})
	result = ExecCommand(deps, args, ctx)
	if result.OK || len(seen) != 2 || seen[1].Tier < 2 ||
		!strings.Contains(seen[1].Command, filepath.Dir(root)) {
		t.Fatalf("git outside the project must be escalated and display its full directory: result=%+v approvals=%+v", result, seen)
	}
}

type plannerFS struct {
	systemFS
	isFile func(string) bool
	isDir  func(string) bool
}

func (f plannerFS) IsFile(path string) bool { return f.isFile(path) }
func (f plannerFS) IsDir(path string) bool  { return f.isDir(path) }
