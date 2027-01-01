package tools

import (
	"testing"

	"deployfix/src/internal/models"
)

func TestVerifyProbeVerdictDataCoversPortlessComposeSuccess(t *testing.T) {
	ctx := NewToolContext(models.ProjectProfile{Root: t.TempDir(), DeployMethod: "compose"},
		models.NewEnvFingerprint(), t.TempDir())
	ctx.RequireOwnedProbe = true
	data := verifyProbeVerdictData(true, "compose", ctx)
	if data == nil {
		t.Fatal("portless compose success must carry structured verdict")
	}
	verified, _ := data.Get("verified")
	plane, _ := data.Get("execution_plane")
	if verified != true || plane != "host-docker" {
		t.Fatalf("unexpected verdict: verified=%v plane=%v", verified, plane)
	}
}
