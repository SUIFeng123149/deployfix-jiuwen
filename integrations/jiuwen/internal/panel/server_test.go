package panel_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"deployfix/src/integrations/jiuwen/internal/panel"
)

func fixtureScript() []panel.Event {
	return []panel.Event{
		{Seq: 1, TS: 1700000000000, Agent: "IntakeScout", Action: "侦察", HandoffTo: "DependencyPlanner", Reason: "形态识别完成"},
		{Seq: 2, TS: 1700000000001, Agent: "DependencyPlanner", Action: "编排", HandoffTo: "Diagnoser", Reason: "启动失败，交给诊断"},
	}
}

// collect 连一次 SSE，把 data 帧收齐（推完即 EOF，所以不会挂住）。
func collect(t *testing.T, url string) []map[string]any {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", got)
	}
	var frames []map[string]any
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var frame map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &frame); err != nil {
			t.Fatalf("帧不是合法 JSON: %q (%v)", line, err)
		}
		frames = append(frames, frame)
	}
	return frames
}

// 判据 N6-a：`GET /api/v1/jiuwen/events` 是 **SSE**，且每帧带字段与理由。
func TestEventsEndpointStreamsSSE(t *testing.T) {
	script := fixtureScript()
	srv := httptest.NewServer(panel.Handler(script))
	defer srv.Close()

	frames := collect(t, srv.URL+panel.EventsPath)
	if len(frames) != len(script) {
		t.Fatalf("frames = %d, want %d: %v", len(frames), len(script), frames)
	}
	if frames[0]["agent"] != "IntakeScout" {
		t.Fatalf("首帧 agent = %v", frames[0]["agent"])
	}
	for i, frame := range frames {
		for _, key := range []string{"seq", "ts", "agent", "action", "handoff_to", "reason"} {
			if _, ok := frame[key]; !ok {
				t.Fatalf("第 %d 帧缺字段 %q: %v", i, key, frame)
			}
		}
		if reason, _ := frame["reason"].(string); reason == "" {
			t.Fatalf("第 %d 帧没带理由（交棒必须给理由）: %v", i, frame)
		}
	}
}

// 同一脚本两次回放，**含记录时刻在内逐条一致**，不复用“当前时间”掩盖来源。
func TestSSESequenceIsDeterministicAcrossReplays(t *testing.T) {
	srv := httptest.NewServer(panel.Handler(fixtureScript()))
	defer srv.Close()

	first := collect(t, srv.URL+panel.EventsPath)
	second := collect(t, srv.URL+panel.EventsPath)

	if len(first) != len(second) {
		t.Fatalf("两次回放帧数不同：%d vs %d", len(first), len(second))
	}
	for i := range first {
		for _, key := range []string{"seq", "ts", "agent", "action", "handoff_to", "reason"} {
			if first[i][key] != second[i][key] {
				t.Fatalf("第 %d 帧 %q 不一致：%v vs %v", i, key, first[i][key], second[i][key])
			}
		}
	}
}

// 面板是**只读**的：任何写方法都必须被拒绝（405），不许留执行入口。
func TestPanelRejectsWrites(t *testing.T) {
	srv := httptest.NewServer(panel.Handler(nil))
	defer srv.Close()
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		req, err := http.NewRequest(method, srv.URL+panel.EventsPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s 返回 %d，期望 405", method, resp.StatusCode)
		}
	}
}

// 未知路径 404（独立 mux 不吞掉别的路由）。
func TestUnknownPathIs404(t *testing.T) {
	srv := httptest.NewServer(panel.Handler(nil))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/v1/jiuwen/nope")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestNewHandlerServesRealPanelAssets(t *testing.T) {
	srv := httptest.NewServer(panel.NewHandler(nil, nil, panel.Assets(), nil))
	defer srv.Close()
	for _, path := range []string{"/", "/panel.html", "/assets/panel.css", "/assets/panel.js"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s status = %d, want 200", path, resp.StatusCode)
		}
		if len(body) == 0 {
			t.Errorf("%s 是空响应", path)
		}
	}
}

func TestPanelRoutesAreReadOnly(t *testing.T) {
	srv := httptest.NewServer(panel.NewHandler(nil, nil, panel.Assets(), nil))
	defer srv.Close()
	for _, path := range []string{"/", "/panel.html", "/assets/panel.css", "/assets/panel.js"} {
		req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, want 405", path, resp.StatusCode)
		}
		if got := resp.Header.Get("Allow"); got != http.MethodGet {
			t.Errorf("POST %s Allow = %q, want GET", path, got)
		}
	}
}

func TestPanelRejectsQueryInjectionOnEveryGetRoute(t *testing.T) {
	srv := httptest.NewServer(panel.NewHandler(nil, nil, panel.Assets(), nil))
	defer srv.Close()
	for _, route := range []string{panel.EventsPath, panel.StatusPath, "/", "/assets/panel.js"} {
		response, err := http.Get(srv.URL + route + "?events=fake.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s?events=... = %d, want 400", route, response.StatusCode)
		}
	}
}

func TestSSEFollowsAppendedEventsWithoutFixtureInjection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(
		`{"seq":1,"ts":1700000000000,"agent":"IntakeScout","action":"侦察","handoff_to":"PLAN","reason":"已识别项目"}`+"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	status := &panel.SourceStatus{
		Path:       path,
		Configured: true,
		State:      "ready",
		Loaded:     len(snap.Events),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	srv := httptest.NewServer(panel.NewHandler(
		snap.Events, status, nil,
		snap.WatchAppends(ctx),
	))
	defer srv.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+panel.EventsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	if !scanner.Scan() || scanner.Text() != "retry: 1000" {
		t.Fatalf("首行 = %q，want retry: 1000", scanner.Text())
	}
	if data := scanData(scanner); data == "" {
		t.Fatal("没有收到首个真实事件")
	}

	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.WriteString(
		`{"seq":2,"ts":1700000001000,"agent":"DependencyPlanner","action":"编排","handoff_to":"DIAGNOSE","reason":"已给出依赖顺序"}` + "\n",
	)
	closeErr := file.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	if data := scanData(scanner); data == "" {
		t.Fatal("追加后没有收到第二个真实事件")
	}
	if len(snap.Events) != 1 {
		t.Fatalf("首个快照被原地改写：len = %d", len(snap.Events))
	}
}

func TestSSEFollowsExternalAppendToReviewedSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	appendEvent := func(line string) {
		t.Helper()
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.WriteString(line + "\n"); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	appendEvent(`{"seq":1,"ts":1700000000000,"agent":"IntakeScout","action":"侦察","handoff_to":"PLAN","reason":"已识别项目"}`)
	snap, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	srv := httptest.NewServer(panel.NewHandler(
		snap.Events, &snap.Status, nil,
		snap.WatchAppends(ctx),
	))
	defer srv.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+panel.EventsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	if data := scanData(scanner); !strings.Contains(data, `"seq":1`) {
		t.Fatalf("快照第一帧 = %q", data)
	}

	appendEvent(`{"seq":2,"ts":1700000001000,"agent":"DependencyPlanner","action":"编排","handoff_to":"DIAGNOSE","reason":"外部追加"}`)
	if data := scanData(scanner); !strings.Contains(data, `"seq":2`) {
		t.Fatalf("外部追加帧 = %q", data)
	}
}

func TestSequentialSSEClientsReceiveLaterRealAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	original := []byte(
		`{"seq":1,"ts":1700000000000,"agent":"IntakeScout","action":"侦察","handoff_to":"PLAN","reason":"已识别项目"}` + "\n",
	)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := panel.ReadEvents(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	srv := httptest.NewServer(panel.NewHandler(
		snapshot.Events, &snapshot.Status, nil, snapshot.WatchAppends(ctx),
	))
	defer srv.Close()
	for seq := 2; seq <= 3; seq++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+panel.EventsPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(resp.Body)
		if data := scanData(scanner); !strings.Contains(data, `"seq":1`) {
			t.Fatalf("连接 %d 快照 = %q", seq-1, data)
		}
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		row := `{"seq":` + strconv.Itoa(seq) + `,"ts":` +
			strconv.Itoa(1700000000000+seq) +
			`,"agent":"Verifier","action":"顺序追加","handoff_to":"","reason":"外部追加"}`
		_, writeErr := file.WriteString(row + "\n")
		closeErr := file.Close()
		if writeErr != nil {
			t.Fatal(writeErr)
		}
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		if data := scanData(scanner); !strings.Contains(data, `"seq":`+strconv.Itoa(seq)) {
			t.Fatalf("连接 %d 追加 = %q", seq-1, data)
		}
		resp.Body.Close()
		if err := os.WriteFile(path, original, 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func TestReadEventsRejectsMalformedSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(`{"seq":1`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := panel.ReadEvents(path)
	if err == nil || !strings.Contains(err.Error(), "第 1 行") {
		t.Fatalf("错误 = %v，want 指明坏行", err)
	}
}

func TestSourceStatusIsServedWithoutInventingEvents(t *testing.T) {
	srv := httptest.NewServer(panel.NewHandler(nil, &panel.SourceStatus{
		Configured: false,
		State:      "not_configured",
		Message:    "设置事件来源后重试",
	}, nil, nil))
	defer srv.Close()
	resp, err := http.Get(srv.URL + panel.StatusPath)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got panel.SourceStatus
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.State != "not_configured" || got.Configured {
		t.Fatalf("source status = %#v", got)
	}
}

func scanData(scanner *bufio.Scanner) string {
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "data: ") {
			return scanner.Text()
		}
	}
	return ""
}
