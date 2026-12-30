package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunSessionStartsJiuwenAfterProjectReady pins the product behavior: once a
// project is actually admitted, the four-agent workflow is started by the
// session runner. Browser lifecycle and event replay must not be part of that
// decision.
func TestRunSessionStartsJiuwenAfterProjectReady(t *testing.T) {
	source, err := os.ReadFile(filepath.Join(".", "run.go"))
	if err != nil {
		t.Fatalf("read run.go: %v", err)
	}
	text := string(source)
	ready := strings.Index(text, `session.Push("project_ready"`)
	start := strings.Index(text, "opts.AutoStartJiuwenWithRoot(")
	if start < 0 {
		start = strings.Index(text, "opts.AutoStartJiuwen(")
	}
	if ready < 0 || start < 0 || start < ready {
		t.Fatalf("AutoStartJiuwen must be called after project_ready (ready=%d start=%d)", ready, start)
	}
	if !strings.Contains(text, "openJiuwen 四 Agent 自动启动失败") {
		t.Fatal("automatic start failure must be visible in the session timeline")
	}
}

func TestRemoteIntakeLeavesSourceAcquisitionToIntakeScout(t *testing.T) {
	source, err := os.ReadFile(filepath.Join(".", "run.go"))
	if err != nil {
		t.Fatalf("read run.go: %v", err)
	}
	text := string(source)
	for _, required := range []string{
		"intake.IsRemote(&locationValue)",
		"opts.AutoStartJiuwenWithRoot(",
		"expectedRoot",
		"IntakeScout 未把源码接入目标目录",
	} {
		if !strings.Contains(text, required) {
			t.Errorf("remote intake must stay inside IntakeScout; missing %q", required)
		}
	}
	if strings.Contains(text, `hostpath.Concat(hostpath.Concat(sessionDir, "intake"), "source")`) {
		t.Error("remote intake must not use an empty staging project as the Agent root")
	}
}
