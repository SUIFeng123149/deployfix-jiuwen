package httpapi

import (
	"net/http"
	"strings"

	"deployfix/src/internal/pyjson"
)

type statusError interface{ HTTPStatus() int }

func httpStatusOf(err error) int {
	if typed, ok := err.(statusError); ok {
		return typed.HTTPStatus()
	}
	return 0
}

func respondError(w http.ResponseWriter, err error, fallback int) {
	if status := httpStatusOf(err); status != 0 {
		writeJSON(w, status, map[string]any{"detail": err.Error()})
		return
	}
	writeError(w, fallback, InternalErrorCode, err.Error())
}

func validateStringField(w http.ResponseWriter, body *pyjson.Object, field string,
	required bool, fallback string) (string, bool) {
	value, present := body.Get(field)
	if !present {
		if required {
			writeJSON(w, http.StatusUnprocessableEntity,
				fastapiField(body, field, "missing", "Field required"))
			return "", false
		}
		return fallback, true
	}
	text, ok := value.(string)
	if !ok {
		writeJSON(w, http.StatusUnprocessableEntity,
			fastapiField(value, field, "string_type", "Input should be a valid string"))
		return "", false
	}
	return text, true
}

// fastapiField 是 `fastapiValidation` 的"任意字段"版（原来那份把 `location` 写死了）。
func fastapiField(input any, field string, kind string, message string) map[string]any {
	return map[string]any{"detail": []any{map[string]any{
		"input": input,
		"loc":   []any{"body", field},
		"msg":   message,
		"type":  kind,
	}}}
}

func (s *Server) sessionsCreate(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	location, ok := validateStringField(w, body, "location", true, "")
	if !ok {
		return
	}
	if strings.TrimSpace(location) == "" {
		writeJSON(w, http.StatusBadRequest,
			map[string]any{"detail": "location 不能为空"})
		return
	}
	mission, ok := validateStringField(w, body, "mission", false, "")
	if !ok {
		return
	}
	deployMode, ok := validateStringField(w, body, "deploy_mode", false, "")
	if !ok {
		return
	}
	deployDir, _ := body.Get("deploy_dir")
	port, _ := body.Get("port")
	text, ok := validateStringField(w, body, "text", false, "")
	if !ok {
		return
	}
	payload, err := s.deps.SessionsCreate(location, mission, deployMode, deployDir, port, text)
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// sessionCancel `POST /api/sessions/{session_id}/cancel`。
func (s *Server) sessionCancel(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.SessionCancel(r.PathValue("session_id"))
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// sessionResume `POST /api/sessions/{session_id}/resume`：以上次会议结论为种子开新会话。
func (s *Server) sessionResume(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.SessionResume(r.PathValue("session_id"))
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) sessionApprove(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	reqID, ok := validateStringField(w, body, "req_id", true, "")
	if !ok {
		return
	}
	choice, ok := validateStringField(w, body, "choice", false, "")
	if !ok {
		return
	}
	approved := truthy(mustGet(body, "approved"))
	selected := stringListField(body, "selected")
	payload, err := s.deps.SessionApprove(r.PathValue("session_id"), reqID, choice,
		choice != "", approved, selected)
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func stringListField(body *pyjson.Object, key string) []string {
	value, present := body.Get(key)
	if !present || value == nil {
		return nil
	}
	raw, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if text, ok := item.(string); ok && text != "" {
			out = append(out, text)
		}
	}
	return out
}

func (s *Server) sessionDelete(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.SessionDelete(r.PathValue("session_id"))
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) sessionAttach(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	location, ok := validateStringField(w, body, "location", true, "")
	if !ok {
		return
	}
	if strings.TrimSpace(location) == "" {
		writeJSON(w, http.StatusBadRequest,
			map[string]any{"detail": "location 不能为空"})
		return
	}
	role, ok := validateStringField(w, body, "role", false, "")
	if !ok {
		return
	}
	deployDir, _ := body.Get("deploy_dir")
	port, _ := body.Get("port")
	payload, err := s.deps.SessionAttach(r.PathValue("session_id"), location, role, deployDir, port)
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// sessionComponents `GET /api/sessions/{session_id}/components`（同上）。
func (s *Server) sessionComponents(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.SessionComponents(r.PathValue("session_id"))
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) selfcheckRun(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	location := ""
	if value, present := body.Get("location"); present && value != nil {
		text, ok := value.(string)
		if !ok {
			writeJSON(w, http.StatusUnprocessableEntity,
				fastapiField(value, "location", "string_type", "Input should be a valid string"))
			return
		}
		location = text
	}
	fix := true
	if value, present := body.Get("fix"); present && value != nil {
		fix = truthy(value)
	}
	payload, err := s.deps.SelfcheckRun(location, fix)
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) sessionRollbackPlan(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.SessionRollbackPlan(r.PathValue("session_id"))
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) sessionRollbackCheck(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.SessionRollbackCheck(r.PathValue("session_id"))
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) sessionRollback(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeOptionalDictBody(w, r)
	if !ok {
		return
	}
	confirm, _ := pyBoolValue(bodyField(body, "confirm"))
	if !confirm {
		writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "回滚会把这次会话备份过的文件" +
			"恢复成快照里的样子，并按部署方式下线服务（git 工作区变更不会自动回滚，命令历史保留）" +
			" —— 这是破坏性动作，请显式确认：请求体给 {\"confirm\": true}"})
		return
	}
	payload, err := s.deps.SessionRollback(r.PathValue("session_id"))
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}
