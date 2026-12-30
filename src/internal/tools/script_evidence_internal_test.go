package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

type scriptEvidenceFake struct{}

func (scriptEvidenceFake) Compose(string, []models.HealthTarget, map[string]any,
	*string, bool) (bool, []string, error) {
	return false, nil, nil
}
func (scriptEvidenceFake) Dockerfile(string, *string, bool) (bool, []string, error) {
	return false, nil, nil
}
func (scriptEvidenceFake) Script([]models.HealthTarget) (bool, []string, error) {
	return false, []string{"no target"}, nil
}
func (scriptEvidenceFake) ExecutedScript(_ []models.HealthTarget,
	path string, stdout string) (bool, []string, error) {
	return true, []string{"executed", path, stdout}, nil
}
func (scriptEvidenceFake) Local([]models.HealthTarget, string, []int) (bool, []string, error) {
	return false, nil, nil
}
func (scriptEvidenceFake) Services([]models.HealthTarget) (bool, []string, error) {
	return false, nil, nil
}
func (scriptEvidenceFake) K8s([]models.HealthTarget) (bool, []string, error) {
	return false, nil, nil
}
func (scriptEvidenceFake) Helm([]models.HealthTarget) (bool, []string, error) {
	return false, nil, nil
}
func (scriptEvidenceFake) WaitK8sPods(string, string, float64) (bool, []string, error) {
	return false, nil, nil
}
func (scriptEvidenceFake) WaitPortReady(int, float64) (bool, []string, error) {
	return false, nil, nil
}
func (scriptEvidenceFake) K8sEvents(string) (bool, []string, error) {
	return false, nil, nil
}
func (scriptEvidenceFake) PortOpen(int) (bool, error) { return false, nil }

func TestVerifyProbeUsesSuccessfulProjectScriptEvidence(t *testing.T) {
	root := t.TempDir()
	ctx := NewToolContext(models.ProjectProfile{
		Root: root, DeployMethod: "script",
	}, models.NewEnvFingerprint(), t.TempDir())
	ctx.ScriptEvidence = &ScriptEvidence{
		Path: filepath.Join(root, "deploy.sh"), Stdout: "deployed from script",
		RecordedAt: 1, Sequence: 1,
	}
	result := VerifyProbe(Deps{Verify: &scriptEvidenceFake{}},
		pyjson.NewObjectFrom(), ctx)
	if len(result.Output) > 800 {
		t.Fatalf("deploy.sh output fell through to the unknown-project guidance: %q", result.Output)
	}
	if !result.OK || result.Output == "no target" {
		t.Fatalf("successful reviewed script evidence was ignored: %+v", result)
	}
	ctx.ScriptEvidence = nil
	result = VerifyProbe(Deps{Verify: &scriptEvidenceFake{}},
		pyjson.NewObjectFrom(), ctx)
	if result.OK || !strings.HasPrefix(result.Output, "no target") {
		t.Fatalf("execution succeeded elsewhere but this context had no receipt: %+v", result)
	}
}

func TestVerifyProbeRequiresEvidenceFromThisInvocation(t *testing.T) {
	root := t.TempDir()
	ctx := NewToolContext(models.ProjectProfile{
		Root: root, DeployMethod: "script",
	}, models.NewEnvFingerprint(), t.TempDir())
	ctx.ScriptEvidence = nil
	result := VerifyProbe(Deps{Verify: &scriptEvidenceFake{}},
		pyjson.NewObjectFrom(), ctx)
	if result.OK {
		t.Fatal("an absent per-call receipt must remain not verified")
	}
	ctx.ScriptEvidence = &ScriptEvidence{
		Path: filepath.Join(root, "deploy.sh"), NotFound: true,
	}
	result = VerifyProbe(Deps{Verify: &scriptEvidenceFake{}},
		pyjson.NewObjectFrom(), ctx)
	if result.OK {
		t.Fatal("a failed or timed-out run must not verify")
	}
}

func TestExecCommandRecordsFailedScriptWithoutTurningItIntoSuccess(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "deploy.sh"), []byte("exit 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deps := Deps{
		FS:         scriptEvidenceFS{root: root},
		Platform:   func() string { return "linux" },
		ExpandUser: func(path string) string { return path },
		Runner: func([]string, string, map[string]string, int,
			func(string)) (*RunResult, error) {
			return &RunResult{Code: 1, Output: "failed"}, nil
		},
		Env: func() map[string]string { return map[string]string{} },
		Toolchain: func(map[string]any) map[string]string {
			return map[string]string{}
		},
		Now:  func() int64 { return 1700000000 },
		UUID: func() string { return "abcdef0123456789" },
	}
	ctx := NewToolContext(models.ProjectProfile{
		Root: root, DeployMethod: "script",
	}, models.NewEnvFingerprint(), root)
	ctx.Config = map[string]any{"approval": map[string]any{
		"tier0": "auto", "tier1": "auto",
		"tier2": "auto", "tier3": "danger",
	}}
	ctx.RequestApproval = func(ApprovalRequest) bool { return true }
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"sh", "deploy.sh"}),
		pyjson.F("justification", "scoped failed-script evidence test")), ctx)
	if result.OK || ctx.ScriptEvidence == nil || !ctx.ScriptEvidence.NotFound {
		t.Fatalf("a failed script must retain a non-success receipt: result=%+v evidence=%+v",
			result, ctx.ScriptEvidence)
	}
	if ctx.ScriptEvidence.ExitCode != 1 ||
		ctx.ScriptEvidence.Stdout != "failed" {
		t.Fatalf("the exact failed script outcome was not retained: %+v",
			ctx.ScriptEvidence)
	}
	if result = VerifyProbe(Deps{Verify: &scriptEvidenceFake{}},
		pyjson.NewObjectFrom(), ctx); result.OK {
		t.Fatal("a failed script receipt must not pass verify_probe")
	}
	if !strings.Contains(result.Output, "未成功完成") ||
		!strings.Contains(result.Output, "failed") {
		t.Fatalf("failed script verification hid its actual evidence: %q",
			result.Output)
	}
}

type scriptEvidenceFS struct{ root string }

func (f scriptEvidenceFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
func (f scriptEvidenceFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
func (f scriptEvidenceFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
func (f scriptEvidenceFS) ReadBytes(path string) ([]byte, error) {
	return os.ReadFile(path)
}
func (f scriptEvidenceFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	return strings.ToValidUTF8(string(data), ""), err
}
func (f scriptEvidenceFS) WriteText(path string, text string) error {
	return os.WriteFile(path, []byte(text), 0o644)
}
func (f scriptEvidenceFS) MkdirAll(path string) error { return os.MkdirAll(path, 0o755) }
func (f scriptEvidenceFS) Unlink(path string) error   { return os.Remove(path) }
func (f scriptEvidenceFS) Rename(oldPath, newPath string) error {
	return os.Rename(oldPath, newPath)
}
func (f scriptEvidenceFS) AllFiles(root, pattern string) []string { return nil }
func (f scriptEvidenceFS) ReadDir(path string) ([]DirEntry, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	rows := make([]DirEntry, 0, len(entries))
	for _, entry := range entries {
		rows = append(rows, DirEntry{Name: entry.Name(), IsDir: entry.IsDir()})
	}
	return rows, nil
}
