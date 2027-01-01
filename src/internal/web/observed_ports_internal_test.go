package web

import (
	"testing"

	"deployfix/src/internal/jiuwenbridge"
)

func TestAuthoritativeJiuwenStatusNeedsVerificationAndRealProbe(t *testing.T) {
	base := jiuwenbridge.Status{WorkflowComplete: true, ProjectVerdict: "healthy",
		Verification: map[string]any{"project_health": "healthy"}}
	if authoritativeJiuwenStatus(base) {
		t.Fatal("workflow text without probe must not be healthy")
	}
	status := base
	status.Observations = []jiuwenbridge.ToolObservation{{Tool: "verify_probe", OK: true, Port: 18090, URL: "http://127.0.0.1:18090/health"}}
	if !authoritativeJiuwenStatus(status) {
		t.Fatal("structured healthy verification with local probe should be authoritative")
	}
	status.Verification = map[string]any{"project_health": "unhealthy", "passed": true}
	if authoritativeJiuwenStatus(status) {
		t.Fatal("explicit unhealthy verification must win")
	}
}

func TestObservedJiuwenPortsRejectForeignAndFailedRows(t *testing.T) {
	status := jiuwenbridge.Status{Observations: []jiuwenbridge.ToolObservation{
		{Tool: "verify_probe", OK: true, Port: 18091, URL: "http://127.0.0.1:18091/health"},
		{Tool: "verify_probe", OK: true, Port: 18092, URL: "http://example.com:18092/health"},
		{Tool: "verify_probe", OK: false, Port: 18093},
		{Tool: "read_file", OK: true, Port: 18094},
		{Tool: "verify_probe", OK: true, Port: 8080, URL: "http://127.0.0.1:8080/health"},
	}}
	got := observedJiuwenPorts(status)
	if len(got) != 2 || got[0] != 18091 || got[1] != 8080 {
		t.Fatalf("observed ports=%v", got)
	}
	// Scheme is preserved for the collector rebuild.
	status.Observations = []jiuwenbridge.ToolObservation{{Tool: "http_probe", OK: true, Port: 18443, URL: "https://127.0.0.1:18443/health"}}
	points := observedJiuwenPoints(status)
	if len(points) != 1 || points[0].Scheme != "https" {
		t.Fatalf("points=%+v", points)
	}
}

func TestObservedJiuwenPointsAcceptsSandboxPreviewURL(t *testing.T) {
	status := jiuwenbridge.Status{Observations: []jiuwenbridge.ToolObservation{{
		Tool: "verify_probe", OK: true, Port: 5000, Sandboxed: true,
		ExecutionPlane: "sandbox", PreviewURL: "http://5000-app.localhost:8080/",
	}}}
	points := observedJiuwenPoints(status)
	if len(points) != 1 || !points[0].Sandboxed || points[0].PreviewURL != "http://5000-app.localhost:8080/" {
		t.Fatalf("sandbox preview observation lost: %+v", points)
	}
}
