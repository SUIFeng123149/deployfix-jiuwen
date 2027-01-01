package httpapi

import (
	"net/http"
	"strings"
)

type RemoteRouteError struct {
	Status  int
	Code    int
	Message string
}

func (e *RemoteRouteError) Error() string { return e.Message }

// HTTPStatus 让本包的 `httpStatusOf` 认出"这条错误自带状态码"。
func (e *RemoteRouteError) HTTPStatus() int { return e.Status }

func remoteError(w http.ResponseWriter, status int, code int, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{
		"code": code, "message": message}})
}

func (s *Server) remoteSessionStart(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(pyStrOr(mustGet(body, "connection")))
	location := strings.TrimSpace(pyStrOr(mustGet(body, "location")))
	if name == "" || location == "" {
		remoteError(w, http.StatusBadRequest, InvalidParamsCode, "需要 connection 与 location")
		return
	}
	payload, err := s.deps.RemoteSessionStart(name, location, body)
	if err != nil {
		if typed, ok := err.(*RemoteRouteError); ok {
			remoteError(w, typed.Status, typed.Code, typed.Message)
			return
		}
		remoteError(w, http.StatusInternalServerError, InternalErrorCode, err.Error())
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) remoteSessionApprove(w http.ResponseWriter, r *http.Request) {
	bridgeID := r.PathValue("bridge_id")
	if !remoteBridgeFor(s.deps, bridgeID) {
		remoteError(w, http.StatusNotFound, InvalidParamsCode, "没有这个远端会话："+bridgeID)
		return
	}
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	requestID := pyStrOr(mustGet(body, "request_id"))
	if requestID == "" {
		remoteError(w, http.StatusBadRequest, InvalidParamsCode, "需要 request_id")
		return
	}
	payload, err := s.deps.RemoteSessionApprove(bridgeID, requestID, truthy(mustGet(body, "allow")))
	if err != nil {
		if typed, ok := err.(*RemoteRouteError); ok {
			remoteError(w, typed.Status, typed.Code, typed.Message)
			return
		}
		remoteError(w, http.StatusInternalServerError, InternalErrorCode, err.Error())
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// remoteSessionStop `POST /api/v1/remote/sessions/{bridge_id}/stop`：请求停止跟随。
func (s *Server) remoteSessionStop(w http.ResponseWriter, r *http.Request) {
	bridgeID := r.PathValue("bridge_id")
	if !remoteBridgeFor(s.deps, bridgeID) {
		remoteError(w, http.StatusNotFound, InvalidParamsCode, "没有这个远端会话："+bridgeID)
		return
	}
	payload, err := s.deps.RemoteSessionStop(bridgeID)
	if err != nil {
		if typed, ok := err.(*RemoteRouteError); ok {
			remoteError(w, typed.Status, typed.Code, typed.Message)
			return
		}
		remoteError(w, http.StatusInternalServerError, InternalErrorCode, err.Error())
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func remoteBridgeFor(deps Deps, bridgeID string) bool {
	if deps.RemoteEvents == nil {
		return false
	}
	stream, ok := deps.RemoteEvents(bridgeID)
	return ok && stream != nil
}
