package web

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/jiuwenbridge"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/store"
)

func TestRunSessionHandsOwnershipToJiuwenWorkflow(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(t.TempDir(), "cloned-project")
	source := "https://github.com/octocat/Hello-World.git"
	session := NewLiveSession("sjiuwen001", source, "bringup",
		pyjson.NewObjectFrom(
			pyjson.F("deploy_dir", target),
			pyjson.F("goal", "inspect source then deploy"),
		), nil, map[string]any{})

	set := func(string) string { return "" }
	var (
		gotProject      string
		gotExpectedRoot string
		gotSource       string
		gotGoal         string
		legacyCalled    bool
	)
	opts := SessionRunnerOptions{
		Home:       home,
		Config:     map[string]any{},
		GateEnv:    set,
		Intake:     intake.System(intake.SystemOptions{GateEnv: set}),
		Selfcheck:  selfcheck.System(selfcheck.SystemOptions{GateEnv: set}),
		Deps:       deps.System(deps.SystemOptions{GateEnv: set}),
		CollectEnv: func() *envfingerprint.Fingerprint { return &envfingerprint.Fingerprint{} },
		AgentDepsFor: func(*LiveSession, string) agent.Deps {
			legacyCalled = true
			t.Fatal("legacy Go agent must not run beside the four-Agent workflow")
			return agent.Deps{}
		},
		AutoStartJiuwenWithRoot: func(runID, project, expectedRoot, mission,
			deployMethod, sourceURL, goal string,
			_ jiuwenbridge.AuthorizeSession) (jiuwenbridge.Status, error) {
			gotProject = project
			gotExpectedRoot = expectedRoot
			gotSource = sourceURL
			gotGoal = goal
			return jiuwenbridge.Status{
				RunID: runID, Status: jiuwenbridge.StatusRunning,
				Project: project, ExpectedRoot: expectedRoot,
			}, nil
		},
		WaitJiuwen: func(ctx context.Context, runID string) jiuwenbridge.Status {
			if ctx == nil {
				t.Error("WaitJiuwen must receive a context")
			}
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target, "README.md"),
				[]byte("cloned by IntakeScout\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return jiuwenbridge.Status{
				RunID: runID, Status: jiuwenbridge.StatusCompleted,
				WorkflowComplete: true, ProjectVerdict: "healthy",
				AgentProgress: []jiuwenbridge.AgentStep{
					{Name: "IntakeScout", Status: jiuwenbridge.StatusCompleted},
					{Name: "DependencyPlanner", Status: jiuwenbridge.StatusCompleted},
					{Name: "Diagnoser", Status: "skipped"},
					{Name: "Verifier", Status: jiuwenbridge.StatusCompleted,
						Summary: "GET /health returned HTTP 200"},
				},
			}
		},
	}

	result := RunSession(opts)(session)
	if legacyCalled {
		t.Fatal("legacy Go agent was invoked")
	}
	state, _ := result.Get("state")
	if state != "HARVEST" {
		t.Fatalf("healthy four-Agent run must settle as HARVEST, got %v (%s)",
			state, result)
	}
	summary, _ := result.Get("summary")
	if text, _ := summary.(string); !strings.Contains(text, "HTTP 200") {
		t.Fatalf("result must retain Verifier evidence, got %q", summary)
	}
	if gotSource != source || gotGoal != "inspect source then deploy" ||
		gotExpectedRoot != target || gotProject != target {
		t.Fatalf("autostart lost request fields: project=%q expected=%q source=%q goal=%q",
			gotProject, gotExpectedRoot, gotSource, gotGoal)
	}
	if filepath.Clean(session.ProjectRoot()) != filepath.Clean(target) {
		t.Fatalf("session root was not refreshed after cloning: %q", session.ProjectRoot())
	}
	if !queueContainsType(session, "project_facts") {
		t.Fatal("session timeline did not publish refreshed project_facts")
	}

	db, err := store.Open(filepath.Join(home, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	row, err := db.Get(session.ID)
	if err != nil || row == nil {
		t.Fatalf("persisted session row missing: %v", err)
	}
	stateValue, _ := row.Get("state")
	if got, _ := stateValue.(string); got != "HARVEST" {
		t.Fatalf("persisted state = %q, want HARVEST", got)
	}
}

func queueContainsType(session *LiveSession, want string) bool {
	for _, item := range session.Queue().Snapshot() {
		value, _ := item.Get("type")
		if value == want {
			return true
		}
	}
	return false
}
