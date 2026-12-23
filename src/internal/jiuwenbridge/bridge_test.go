package jiuwenbridge

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProbeParsesStatusAndDoesNotRunAgents(t *testing.T) {
	runtimeDir := t.TempDir()
	python := filepath.Join(runtimeDir, "python.exe")
	mcp := filepath.Join(runtimeDir, "deployfix-mcp.exe")
	writeTestFile(t, python)
	writeTestFile(t, mcp)
	var gotArgs []string
	bridge := New(Options{
		Python: python, RuntimeDir: runtimeDir, MCP: mcp,
		Environ: func() []string { return []string{"DEPLOYFIX_HOME=" + runtimeDir} },
		Start: func(_ context.Context, name string, args []string, _ []string,
			out io.Writer) (Process, error) {
			if name != python {
				t.Fatalf("Python 路径 %q，期望 %q", name, python)
			}
			gotArgs = append([]string{}, args...)
			_, _ = io.WriteString(out, `{"event":"status","status":"ready","installed":true,"model_configured":true,"model":"demo","api_base":"https://example.invalid/v1","mcp_available":true,"mcp_path":"`+filepath.ToSlash(mcp)+`","agents":{"enabled":true,"invoked":false,"mode":"degraded","status":"unknown"},"sandbox":{"enabled":true,"available":false,"detail":"external"},"memory":{"enabled":false,"available":false,"detail":"disabled"}}`+"\n")
			return &fakeProcess{}, nil
		},
	})

	status := bridge.Probe(context.Background())

	if status.Status != StatusReady || !status.ModelConfigured || !status.Installed {
		t.Fatalf("探测结果不对：%+v", status)
	}
	if strings.Join(gotArgs, " ") != "-m ojw.runtime probe --binary "+mcp {
		t.Fatalf("探测参数不对：%v", gotArgs)
	}
	if status.ProjectVerdict != "not_run" {
		t.Fatalf("仅探测时项目结论应为 not_run，实际 %q", status.ProjectVerdict)
	}
}

func TestStartRejectsConcurrentRuns(t *testing.T) {
	runtimeDir := t.TempDir()
	python := filepath.Join(runtimeDir, "python.exe")
	mcp := filepath.Join(runtimeDir, "deployfix-mcp.exe")
	project := filepath.Join(runtimeDir, "project")
	writeTestFile(t, python)
	writeTestFile(t, mcp)
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	probeRelease := make(chan struct{})
	bridge := New(Options{
		Python: python, RuntimeDir: runtimeDir, MCP: mcp,
		Environ: func() []string { return nil },
		Start: func(_ context.Context, _ string, _ []string, _ []string,
			_ io.Writer) (Process, error) {
			return &blockingProcess{release: probeRelease}, nil
		},
	})
	// Probe uses the same fake process, so end it before starting the workflow.
	close(probeRelease)
	_ = bridge.Probe(context.Background())
	// Replace the process seam with a blocking workflow process.
	bridge.opts.Start = func(_ context.Context, _ string, _ []string, _ []string,
		_ io.Writer) (Process, error) {
		return &blockingProcess{release: release}, nil
	}

	if _, err := bridge.Start(RunRequest{Project: project}); err != nil {
		t.Fatalf("第一次启动失败：%v", err)
	}
	if _, err := bridge.Start(RunRequest{Project: project}); err == nil ||
		!strings.Contains(err.Error(), "已在运行") {
		t.Fatalf("并发启动必须被拒绝，实际错误 %v", err)
	}
	close(release)
	waitForStatus(t, bridge, StatusFailed)
}

func TestEventsAreReplayableAndWorkflowCompletionIsRecorded(t *testing.T) {
	bridge := New(Options{})
	bridge.emit(Event{Event: "agent_started", Agent: "IntakeScout"})
	ok := true
	bridge.applyEvent(Event{Event: "agent_completed", Agent: "IntakeScout", OK: &ok})
	bridge.applyEvent(Event{Event: "workflow_completed", WorkflowComplete: true,
		ProjectVerdict: "healthy"})

	events, _, remove := bridge.Events(1)
	defer remove()
	if len(events) != 2 || events[0].Seq != 2 || events[1].Event != "workflow_completed" {
		t.Fatalf("事件补发不对：%+v", events)
	}
	status := bridge.Status()
	if status.Status != StatusCompleted || status.ProjectVerdict != "healthy" ||
		!status.WorkflowComplete {
		t.Fatalf("完成状态不对：%+v", status)
	}
}

type fakeProcess struct{}

func (*fakeProcess) Wait() error { return nil }
func (*fakeProcess) Kill() error { return nil }

type blockingProcess struct {
	release chan struct{}
	once    sync.Once
}

func (p *blockingProcess) Wait() error {
	p.once.Do(func() { <-p.release })
	return errors.New("test process ended")
}

func (*blockingProcess) Kill() error { return nil }

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitForStatus(t *testing.T, bridge *Bridge, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if bridge.Status().Status == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等不到状态 %q，当前 %+v", want, bridge.Status())
}
