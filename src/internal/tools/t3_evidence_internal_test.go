package tools

import (
	"strings"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

type t3EvidenceSnapshot struct {
	entries []any
	records [][]string
}

func (s *t3EvidenceSnapshot) Entries() []any { return s.entries }

func (s *t3EvidenceSnapshot) RecordExecPre(argv []string) any {
	s.records = append(s.records, append([]string{}, argv...))
	entry := pyjson.NewObjectFrom(pyjson.F("kind", "exec_pre"), pyjson.F("argv", argv))
	s.entries = append(s.entries, entry)
	return entry
}

func (s *t3EvidenceSnapshot) BackupFile(path string) (any, error) {
	return pyjson.NewObjectFrom(pyjson.F("path", path)), nil
}

func t3LegacyDeps(runner func([]string, string, map[string]string, int,
	func(string)) (*RunResult, error),
	launcher func([]string, string, map[string]string, string) (int, error)) Deps {
	return Deps{
		FS:         t3TestFS{},
		ExpandUser: func(path string) string { return path },
		Platform:   func() string { return "linux" },
		Runner:     runner,
		BgLauncher: launcher,
		Env:        func() map[string]string { return map[string]string{} },
		Toolchain:  func(map[string]any) map[string]string { return map[string]string{} },
		GateEnv:    func(string) string { return "" },
		UUID:       func() string { return "test" },
		Now:        func() int64 { return 1 },
	}
}

// A T3 snapshot entry is audit evidence, not execution. Denying the required
// approval must leave both execution primitives untouched while preserving the
// pre-execution snapshot entry used by the existing rollback flow.
func TestT3SnapshotEvidenceDoesNotExecute(t *testing.T) {
	root := t.TempDir()
	snapshot := &t3EvidenceSnapshot{}
	runnerCalls := 0
	launcherCalls := 0
	deps := Deps{
		FS:         t3TestFS{},
		ExpandUser: func(path string) string { return path },
		Platform:   func() string { return "linux" },
		Runner: func([]string, string, map[string]string, int,
			func(string)) (*RunResult, error) {
			runnerCalls++
			return &RunResult{Code: 0}, nil
		},
		BgLauncher: func([]string, string, map[string]string, string) (int, error) {
			launcherCalls++
			return 1, nil
		},
		Env:           func() map[string]string { return map[string]string{} },
		Toolchain:     func(map[string]any) map[string]string { return map[string]string{} },
		GateEnv:       func(string) string { return "" },
		UUID:          func() string { return "test" },
		Now:           func() int64 { return 1 },
		Verify:        nil,
		ClusterPlan:   nil,
		ResolveTool:   nil,
		GetKB:         nil,
		ProjectIssues: nil,
	}
	ctx := NewToolContext(models.ProjectProfile{Root: root}, models.EnvFingerprint{}, t.TempDir())
	ctx.Snapshot = snapshot
	ctx.RequestApproval = func(ApprovalRequest) bool { return false }

	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"rm", "-rf", "/"}),
		pyjson.F("justification", "T3 evidence test"),
	), ctx)

	if result.OK || !strings.Contains(result.Output, "用户拒绝") {
		t.Fatalf("denied T3 result = %+v", result)
	}
	if runnerCalls != 0 || launcherCalls != 0 {
		t.Fatalf("T3 execution calls: runner=%d launcher=%d", runnerCalls, launcherCalls)
	}
	if len(snapshot.records) != 1 {
		t.Fatalf("exec_pre evidence records = %d, want 1", len(snapshot.records))
	}
	t.Logf("t3_snapshot_executions=%d", runnerCalls+launcherCalls)
}

// A legacy context has no sandbox sink. It must still gather the existing
// approval and snapshot evidence, then refuse T3 before the host runner.
func TestT3RefusedBeforeHostWhenSandboxSinkDisabled(t *testing.T) {
	root := t.TempDir()
	snapshot := &t3EvidenceSnapshot{}
	runnerCalls := 0
	launcherCalls := 0
	deps := t3LegacyDeps(
		func([]string, string, map[string]string, int, func(string)) (*RunResult, error) {
			runnerCalls++
			return &RunResult{Code: 0, Output: "host executed"}, nil
		},
		func([]string, string, map[string]string, string) (int, error) {
			launcherCalls++
			return 1, nil
		},
	)
	ctx := NewToolContext(models.ProjectProfile{Root: root}, models.EnvFingerprint{}, t.TempDir())
	ctx.Snapshot = snapshot
	ctx.RequestApproval = func(ApprovalRequest) bool { return true }

	result := ExecCommand(deps, pyjson.NewObjectFrom(
		pyjson.F("argv", []any{"rm", "-rf", "/"}),
		pyjson.F("justification", "disabled-gate T3 regression"),
	), ctx)

	if result.OK || !strings.Contains(result.Output, "T3") {
		t.Fatalf("disabled-gate T3 result = %+v", result)
	}
	if runnerCalls != 0 || launcherCalls != 0 {
		t.Fatalf("t3_legacy_executions=%d, want 0", runnerCalls+launcherCalls)
	}
	if len(snapshot.records) != 2 {
		t.Fatalf("exec_pre evidence records = %d, want 2", len(snapshot.records))
	}
	t.Logf("t3_legacy_executions=%d", runnerCalls+launcherCalls)
}

type t3TestFS struct{}

func (t3TestFS) Exists(string) bool                 { return false }
func (t3TestFS) IsFile(string) bool                 { return false }
func (t3TestFS) IsDir(string) bool                  { return true }
func (t3TestFS) ReadBytes(string) ([]byte, error)   { return nil, nil }
func (t3TestFS) ReadText(string) (string, error)    { return "", nil }
func (t3TestFS) WriteText(string, string) error     { return nil }
func (t3TestFS) MkdirAll(string) error              { return nil }
func (t3TestFS) Unlink(string) error                { return nil }
func (t3TestFS) Rename(string, string) error        { return nil }
func (t3TestFS) AllFiles(string, string) []string   { return nil }
func (t3TestFS) ReadDir(string) ([]DirEntry, error) { return nil, nil }
