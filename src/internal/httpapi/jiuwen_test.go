package httpapi_test

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/jiuwenbridge"
)

func jiuwenTestServer(t *testing.T) (*httptest.Server, *jiuwenbridge.Bridge) {
	t.Helper()
	bridge := jiuwenbridge.New(jiuwenbridge.Options{})
	server := httptest.NewServer(httpapi.New(httpapi.Deps{
		Version: "0.0.0-test",
		Token:   func() string { return "tok" },
		Jiuwen: &httpapi.JiuwenDeps{
			Status: bridge.Status,
			Probe: func() jiuwenbridge.Status {
				return jiuwenbridge.Status{
					Status:         jiuwenbridge.StatusNeedsConfiguration,
					Detail:         "模型配置缺少 API Key",
					ProjectVerdict: "not_run",
				}
			},
			Start: func(request jiuwenbridge.RunRequest) (jiuwenbridge.Status, error) {
				return jiuwenbridge.Status{}, nil
			},
			Events: bridge.Events,
		},
	}).Handler())
	t.Cleanup(server.Close)
	return server, bridge
}

func TestJiuwenRoutesRequireToken(t *testing.T) {
	server, _ := jiuwenTestServer(t)
	response, err := http.Get(server.URL + "/api/v1/jiuwen/status")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无 token 应当 401，实际 %d", response.StatusCode)
	}
}

func TestJiuwenStatusAndProbe(t *testing.T) {
	server, _ := jiuwenTestServer(t)
	request, _ := http.NewRequest(http.MethodGet, server.URL+"/api/v1/jiuwen/status", nil)
	request.Header.Set("X-DeployFix-Token", "tok")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var status jiuwenbridge.Status
	if err := json.NewDecoder(response.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	if status.Status != jiuwenbridge.StatusUnknown ||
		status.ProjectVerdict != "not_run" {
		t.Fatalf("初始状态不对：%+v", status)
	}

	request, _ = http.NewRequest(http.MethodPost, server.URL+"/api/v1/jiuwen/probe",
		strings.NewReader("{}"))
	request.Header.Set("X-DeployFix-Token", "tok")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if err := json.NewDecoder(response.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	if status.Status != jiuwenbridge.StatusNeedsConfiguration ||
		status.Detail == "" {
		t.Fatalf("探测状态不对：%+v", status)
	}
}

func TestJiuwenEventsReplayAndFinish(t *testing.T) {
	server, bridge := jiuwenTestServer(t)
	bridge.EmitForTest(jiuwenbridge.Event{
		Event: "agent_started", Agent: "IntakeScout", Mode: "live",
	})
	ok := true
	bridge.EmitForTest(jiuwenbridge.Event{
		Event: "agent_completed", Agent: "IntakeScout", OK: &ok,
	})
	bridge.EmitForTest(jiuwenbridge.Event{
		Event: "workflow_completed", WorkflowComplete: true,
		ProjectVerdict: "healthy",
	})

	request, _ := http.NewRequest(http.MethodGet,
		server.URL+"/api/v1/jiuwen/events?after=1", nil)
	request.Header.Set("X-DeployFix-Token", "tok")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("事件流应当 200，实际 %d", response.StatusCode)
	}
	done := make(chan []string, 1)
	go func() {
		var frames []string
		scanner := bufio.NewScanner(response.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				frames = append(frames, strings.TrimPrefix(line, "data: "))
			}
		}
		done <- frames
	}()
	select {
	case frames := <-done:
		if len(frames) != 3 ||
			!strings.Contains(frames[0], `"type": "agent_started"`) ||
			!strings.Contains(frames[1], `"type": "agent_completed"`) ||
			!strings.Contains(frames[2], `"workflow_completed": true`) ||
			!strings.Contains(frames[2], `"project_verdict": "healthy"`) {
			t.Fatalf("补发帧不对：%v", frames)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("已完成的事件流没有收尾")
	}
}
