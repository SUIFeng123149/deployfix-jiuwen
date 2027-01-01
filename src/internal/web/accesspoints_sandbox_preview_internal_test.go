package web

import (
	"fmt"
	"strings"
	"testing"
)

func TestSandboxPreviewURLForUsesPublishedBase(t *testing.T) {
	got := sandboxPreviewURLFor(5057, "http://127.0.0.1:18080")
	if got != "http://5057-app.localhost:18080/" {
		t.Fatalf("preview=%q", got)
	}
	if base := publishedSandboxBase(got); base != "http://127.0.0.1:18080" {
		t.Fatalf("base=%q", base)
	}
	if sandboxPreviewURLFor(0, "http://127.0.0.1:18080") != "" {
		t.Fatal("invalid port must not produce a preview link")
	}
}

func TestSandboxPreviewLearnsPublishedBaseFromVerifiedLink(t *testing.T) {
	collector := &portCollector{}
	collector.markSandboxPortsFromPreview("http://5057-app.localhost:18080/")
	session := &LiveSession{portObserved: collector}
	session.RetainObservedPoints([]ObservedPoint{
		{Port: 5057, Scheme: "http", Sandboxed: true, PreviewURL: "http://5057-app.localhost:18080/"},
		{Port: 5000, Scheme: "http", Sandboxed: true},
	})
	points := session.accessPointsFor()
	if len(points) != 2 {
		t.Fatalf("points=%v", points)
	}
	found := false
	for _, raw := range points {
		if strings.Contains(fmt.Sprint(raw), "http://5000-app.localhost:18080/") {
			found = true
		}
	}
	if !found {
		t.Fatalf("second port did not reuse the published AIO base: %v", points)
	}
}
