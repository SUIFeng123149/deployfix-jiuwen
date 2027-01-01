package tools

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGatedHTTPResolvesWildcardLocalhostToLoopback(t *testing.T) {
	var seenHost string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHost = r.Host
		w.WriteHeader(200)
	}))
	defer server.Close()
	hostPort := strings.TrimPrefix(server.URL, "http://")
	_, port, ok := strings.Cut(hostPort, ":")
	if !ok {
		t.Fatalf("unexpected test server url %q", server.URL)
	}
	deps := System(SystemOptions{GateEnv: func(string) string { return "1" }})
	// The Host header keeps the preview hostname; only the dial target is loopback.
	got, err := deps.HTTP(HTTPRequest{
		URL: "http://5057-app.localhost:" + port + "/", TimeoutSeconds: 5,
	})
	if err != nil {
		t.Fatalf("wildcard localhost must dial loopback: %v", err)
	}
	if got.Status != 200 {
		t.Fatalf("status=%d", got.Status)
	}
	if seenHost != "5057-app.localhost:"+port {
		t.Fatalf("Host header changed: %q", seenHost)
	}
}
