package mcp

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

func TestEveryApprovalRunsInsideConfirmedEntryPoint(t *testing.T) {
	root := t.TempDir()
	if err := writeText(filepath.Join(root, "target.txt"), "before\n"); err != nil {
		t.Fatal(err)
	}
	ctx := tools.NewToolContext(
		models.ProjectProfile{
			Root: root, DeployMethod: "compose", ComposeFile: stringPtr("docker-compose.yml"),
			HealthTargets: []models.HealthTarget{{
				ComposeService: stringPtr("web"), Port: intPtr(8080),
			}},
		}, models.EnvFingerprint{}, t.TempDir())
	ctx.Config["approval"] = map[string]any{"tier1": "confirm-once"}
	result := CallToolConfirmed(
		tools.DefaultRegistry(), true, ctx, "fs_patch",
		pyjson.NewObjectFrom(
			pyjson.F("path", "target.txt"),
			pyjson.F("old", "before\n"),
			pyjson.F("new", "after\n"),
		),
		func(request tools.ApprovalRequest) bool {
			return request.Description != "" && request.Diff != ""
		},
	)
	if !result.OK {
		t.Fatalf("confirmed file change failed: %s", result.Output)
	}
	data, err := readText(filepath.Join(root, "target.txt"))
	if err != nil || data != "after\n" {
		t.Fatalf("file content=%q err=%v", data, err)
	}
}

func TestIntrospectionStartIsRefusedWithoutApproval(t *testing.T) {
	root := t.TempDir()
	if err := writeText(filepath.Join(root, "docker-compose.yml"),
		"services:\n  web:\n    image: nginx\n"); err != nil {
		t.Fatal(err)
	}
	ctx := tools.NewToolContext(
		models.ProjectProfile{
			Root: root, DeployMethod: "compose", ComposeFile: stringPtr("docker-compose.yml"),
			HealthTargets: []models.HealthTarget{{
				ComposeService: stringPtr("web"), Port: intPtr(8080),
			}},
		}, models.EnvFingerprint{}, t.TempDir())
	ctx.Config["approval"] = map[string]any{"tier1": "confirm-once"}
	called := false
	result := CallToolConfirmed(
		tools.DefaultRegistry(), false, ctx, "verify_probe",
		pyjson.NewObjectFrom(pyjson.F("service", "web")), func(tools.ApprovalRequest) bool {
			called = true
			return false
		},
	)
	if !called {
		t.Fatal("an introspection start must consult the approval callback")
	}
	if result.OK {
		t.Fatalf("unapproved service start must not be healthy: %s", result.Output)
	}
}

func writeText(path, text string) error {
	return os.WriteFile(path, []byte(text), 0o644)
}

func readText(path string) (string, error) {
	data, err := os.ReadFile(path)
	return string(data), err
}

func stringPtr(value string) *string { return &value }

func intPtr(value int) *int { return &value }
