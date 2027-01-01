package tools

import (
	"strings"
	"testing"

	"deployfix/src/internal/models"
)

func TestProbeAttributionScriptNoPortNeedsEvidence(t *testing.T) {
	root := t.TempDir()
	ctx := NewToolContext(models.ProjectProfile{Root: root, DeployMethod: "script"}, models.NewEnvFingerprint(), root)
	ctx.RequireOwnedProbe = true
	if ok, _ := probeAttribution(ctx, nil); ok {
		t.Fatal("script without evidence must not pass")
	}
	ctx.ScriptEvidence = &ScriptEvidence{Path: root + "/deploy.sh", Stdout: "ok", RecordedAt: 1, Sequence: 1}
	if ok, reason := probeAttribution(ctx, nil); !ok {
		t.Fatalf("script evidence should pass: %s", reason)
	}
}

func TestProbeAttributionComposeWithPortDoesNotNeedPid(t *testing.T) {
	port := 18081
	targets := []models.HealthTarget{{Port: &port}}
	ctx := NewToolContext(models.ProjectProfile{Root: t.TempDir(), DeployMethod: "compose", HealthTargets: targets}, models.NewEnvFingerprint(), t.TempDir())
	ctx.RequireOwnedProbe = true
	if ok, reason := probeAttribution(ctx, targets); !ok {
		t.Fatalf("compose mapped port should pass: %s", reason)
	}
}

func TestProbeAttributionForeignOrAioPortIsRejected(t *testing.T) {
	port := 8080
	targets := []models.HealthTarget{{Port: &port}}
	ctx := NewToolContext(models.ProjectProfile{Root: t.TempDir(), DeployMethod: "local", HealthTargets: targets}, models.NewEnvFingerprint(), t.TempDir())
	ctx.RequireOwnedProbe = true
	ctx.ExcludedPorts = []int{8080}
	ctx.OwnedProbe = func(int) (bool, string) { return false, "监听者是 AIO 控制面" }
	ok, reason := probeAttribution(ctx, targets)
	if ok || !strings.Contains(reason, "AIO") {
		t.Fatalf("AIO foreign port accepted: ok=%v reason=%s", ok, reason)
	}
}

func TestProbeAttributionUsesDurableOwnerOverTransientPid(t *testing.T) {
	port := 18082
	targets := []models.HealthTarget{{Port: &port}}
	ctx := NewToolContext(models.ProjectProfile{Root: t.TempDir(), DeployMethod: "local", HealthTargets: targets}, models.NewEnvFingerprint(), t.TempDir())
	ctx.RequireOwnedProbe = true
	ctx.BgPids = []int{999}
	ctx.OwnedProbe = func(int) (bool, string) { return true, "" }
	if ok, reason := probeAttribution(ctx, targets); !ok {
		t.Fatalf("owned persistent port rejected: %s", reason)
	}
	ctx.OwnedProbe = func(int) (bool, string) { return false, "other service" }
	if ok, reason := probeAttribution(ctx, targets); ok || !strings.Contains(reason, "other service") {
		t.Fatalf("foreign port must override stale BgPids: ok=%v reason=%s", ok, reason)
	}
}
