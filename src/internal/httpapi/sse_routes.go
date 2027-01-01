package httpapi

import (
	"net/http"

	"deployfix/src/internal/selfcheck"
)

var selfcheckGates = []GateSpec{
	{Env: selfcheck.EnvAllowSubprocess, What: "环境自检"},
	{Env: selfcheck.EnvAllowNetwork, What: "本地模型探测"},
	{Env: selfcheck.EnvAllowWrite, What: "自动修复写盘"},
}

func (s *Server) sessionEvents(w http.ResponseWriter, r *http.Request) {
	queue, ok := s.deps.SessionEvents(r.PathValue("session_id"))
	if !ok || queue == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "会话不存在"})
		return
	}
	writeEventStream(r.Context(), w, queue, r.Header.Get("Last-Event-ID"))
}

func (s *Server) selfcheckStart(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	location := pyStrOr(mustGet(body, "location"))
	fix := truthy(mustGet(body, "fix"))
	work := s.deps.SelfcheckWork
	gateAudit := func(progress func(string)) []string {
		return GateAudit(s.deps.GateEnv, progress, selfcheckGates...)
	}
	jobID := s.deps.SelfcheckJobs.Start(func(progress func(string)) (any, error) {
		gateAudit(progress)
		return work(location, fix, progress)
	})
	writeJSON(w, http.StatusOK, map[string]any{"job_id": jobID, "kind": "transient"})
}

// selfcheckEvents `GET /api/selfcheck/{job_id}/events`：自检进度流（SSE）。
func (s *Server) selfcheckEvents(w http.ResponseWriter, r *http.Request) {
	queue, ok := s.deps.SelfcheckJobs.Lookup(r.PathValue("job_id"))
	if !ok || queue == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "自检任务不存在"})
		return
	}
	writeEventStream(r.Context(), w, queue, r.Header.Get("Last-Event-ID"))
}

func (s *Server) remoteEvents(w http.ResponseWriter, r *http.Request) {
	bridgeID := r.PathValue("bridge_id")
	stream, ok := s.deps.RemoteEvents(bridgeID)
	if !ok || stream == nil {
		writeError(w, http.StatusNotFound, InvalidParamsCode, "没有这个远端会话："+bridgeID)
		return
	}
	after := 0
	if raw := r.URL.Query().Get("after"); raw != "" {
		if parsed, ok := parseIntText(raw); ok {
			after = parsed
		}
	}
	writeRemoteStream(r.Context(), w, stream, after)
}
