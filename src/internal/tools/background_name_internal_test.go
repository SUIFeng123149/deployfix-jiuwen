package tools

import (
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

func TestBackgroundLogNameUsesExecutableBasename(t *testing.T) {
	root := t.TempDir()
	session := t.TempDir()
	var pending string
	deps := Deps{
		FS:         t3TestFS{},
		ExpandUser: func(path string) string { return path },
		Platform:   func() string { return "windows" },
		Runner: func([]string, string, map[string]string, int,
			func(string)) (*RunResult, error) {
			return &RunResult{Code: 0}, nil
		},
		BgLauncher: func(_ []string, _ string, _ map[string]string, path string) (int, error) {
			pending = path
			return 77, nil
		},
		Env:       func() map[string]string { return map[string]string{} },
		Toolchain: func(map[string]any) map[string]string { return map[string]string{} },
		GateEnv:   func(string) string { return "1" },
		UUID:      func() string { return "safe" },
		Now:       func() int64 { return 1 },
	}
	ctx := NewToolContext(models.ProjectProfile{Root: root}, models.EnvFingerprint{}, session)
	ctx.RequestApproval = func(ApprovalRequest) bool { return true }
	ctx.ApprovedT1 = map[string]bool{}
	ctx.ApprovedFamilies = map[string]bool{}
	executable := filepath.Join(t.TempDir(), "python.exe")
	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{executable, "-m", "http.server", "18087"}),
		pyjson.F("justification", "验证后台日志文件名"),
		pyjson.F("background", true),
		pyjson.F("port", 18087),
	), ctx)
	if !result.OK {
		t.Fatalf("background launch failed: %+v", result)
	}
	base := filepath.Base(pending)
	if strings.Contains(base, ":") || strings.Contains(base, `\`) ||
		!strings.HasPrefix(base, "bg-python.exe-") {
		t.Fatalf("unsafe background log filename: %q", base)
	}
}
