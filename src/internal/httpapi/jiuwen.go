package httpapi

// openJiuwen routes are part of the authenticated /api/v1 surface. The
// workflow itself remains read-only from this package's point of view: it
// starts a supervised runtime and streams validated events.

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"deployfix/src/internal/jiuwenbridge"
	"deployfix/src/internal/pyjson"
)

// JiuwenDeps is optional; when nil the routes stay unregistered.
type JiuwenDeps struct {
	Status func() jiuwenbridge.Status
	Probe  func() jiuwenbridge.Status
	Start  func(jiuwenbridge.RunRequest) (jiuwenbridge.Status, error)
	Events func(after int) ([]jiuwenbridge.Event, <-chan jiuwenbridge.Event,
		func())
}

func (s *Server) jiuwenStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.deps.Jiuwen.Status())
}

func (s *Server) jiuwenRunStatus(w http.ResponseWriter, r *http.Request) {
	status := s.deps.Jiuwen.Status()
	runID := r.PathValue("run_id")
	if status.RunID != runID {
		writeError(w, http.StatusNotFound, InvalidParamsCode,
			"没有当前部署会话的 openJiuwen 状态")
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) jiuwenProbe(w http.ResponseWriter, r *http.Request) {
	status := s.deps.Jiuwen.Probe()
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) jiuwenStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Project      string `json:"project"`
		Mission      string `json:"mission"`
		DeployMethod string `json:"deploy_method"`
		RunID        string `json:"run_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, InvalidParamsCode,
			"请求体必须是 JSON：project / mission / deploy_method")
		return
	}
	status, err := s.deps.Jiuwen.Start(jiuwenbridge.RunRequest{
		Project: body.Project, Mission: body.Mission,
		DeployMethod: body.DeployMethod,
		RunID:        body.RunID,
	})
	if err != nil {
		writeError(w, http.StatusConflict, InvalidParamsCode, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, status)
}

func (s *Server) jiuwenEvents(w http.ResponseWriter, r *http.Request) {
	after := 0
	if raw := r.URL.Query().Get("after"); raw != "" {
		if parsed, ok := parseIntText(raw); ok {
			after = parsed
		}
	}
	history, live, remove := s.deps.Jiuwen.Events(after)
	defer remove()
	out := newSSEWriter(w)
	for _, event := range history {
		s.writeJiuwenEvent(out, event)
	}
	status := s.deps.Jiuwen.Status()
	finished := false
	if len(history) > 0 {
		last := history[len(history)-1].Event
		finished = last == "workflow_completed" || last == "runtime_failed"
	}
	if finished || status.Status == jiuwenbridge.StatusCompleted ||
		status.Status == jiuwenbridge.StatusFailed {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(SSEHeartbeat):
			out.heartbeat()
		case event := <-live:
			s.writeJiuwenEvent(out, event)
			if event.Event == "workflow_completed" ||
				event.Event == "runtime_failed" {
				return
			}
		}
	}
}

func (s *Server) jiuwenRunEvents(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")
	status := s.deps.Jiuwen.Status()
	if status.RunID != "" && status.RunID != runID {
		writeError(w, http.StatusNotFound, InvalidParamsCode,
			"没有当前部署会话的 openJiuwen 事件")
		return
	}
	after := 0
	if raw := r.URL.Query().Get("after"); raw != "" {
		if parsed, ok := parseIntText(raw); ok {
			after = parsed
		}
	}
	history, live, remove := s.deps.Jiuwen.Events(after)
	defer remove()
	out := newSSEWriter(w)
	lastEvent := ""
	for _, event := range history {
		if event.RunID != "" && event.RunID != runID {
			continue
		}
		s.writeJiuwenEvent(out, event)
		lastEvent = event.Event
	}
	finished := lastEvent == "workflow_completed" || lastEvent == "runtime_failed"
	if finished || status.Status == jiuwenbridge.StatusCompleted ||
		status.Status == jiuwenbridge.StatusFailed {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(SSEHeartbeat):
			out.heartbeat()
		case event := <-live:
			if event.RunID != "" && event.RunID != runID {
				continue
			}
			s.writeJiuwenEvent(out, event)
			if event.Event == "workflow_completed" ||
				event.Event == "runtime_failed" {
				return
			}
		}
	}
}

func (s *Server) writeJiuwenEvent(out *sseWriter, event jiuwenbridge.Event) {
	payload := pyjson.NewObjectFrom(
		pyjson.F("seq", event.Seq),
		pyjson.F("type", event.Event),
		pyjson.F("payload", jiwenEventPayload(event)),
	)
	out.frame(&event.Seq, payload)
}

func jiwenEventPayload(event jiuwenbridge.Event) *pyjson.Object {
	fields := []pyjson.Field{
		pyjson.F("agent", event.Agent),
		pyjson.F("state", event.State),
		pyjson.F("mode", event.Mode),
		pyjson.F("summary", event.Summary),
		pyjson.F("detail", event.Detail),
		pyjson.F("code", event.Code),
	}
	if event.RunID != "" {
		fields = append(fields, pyjson.F("run_id", event.RunID))
	}
	if event.Project != "" {
		fields = append(fields, pyjson.F("project", event.Project))
	}
	if event.ExpectedRoot != "" {
		fields = append(fields, pyjson.F("expected_root", event.ExpectedRoot))
	}
	if event.OK != nil {
		fields = append(fields, pyjson.F("ok", *event.OK))
	}
	if event.Invoked != nil {
		fields = append(fields, pyjson.F("invoked", pyjson.AsList(event.Invoked)))
	}
	if event.Tool != "" {
		fields = append(fields, pyjson.F("tool", event.Tool))
	}
	if event.Args != "" {
		fields = append(fields, pyjson.F("args", event.Args))
	}
	if event.CallID != "" {
		fields = append(fields, pyjson.F("call_id", event.CallID))
	}
	if event.Output != "" {
		fields = append(fields, pyjson.F("output", event.Output))
	}
	if event.DurationMS > 0 {
		fields = append(fields, pyjson.F("duration_ms", event.DurationMS))
	}
	if event.ExitCode != nil {
		fields = append(fields, pyjson.F("exit_code", *event.ExitCode))
	}
	if event.Iteration > 0 {
		fields = append(fields, pyjson.F("iteration", event.Iteration))
	}
	if event.ElapsedS > 0 {
		fields = append(fields, pyjson.F("elapsed_s", event.ElapsedS))
	}
	if event.WorkflowComplete {
		fields = append(fields, pyjson.F("workflow_completed", true))
	}
	if event.ProjectVerdict != "" {
		fields = append(fields, pyjson.F("project_verdict", event.ProjectVerdict))
	}
	return pyjson.NewObjectFrom(fields...)
}
