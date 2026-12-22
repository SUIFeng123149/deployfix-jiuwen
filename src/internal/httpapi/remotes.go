package httpapi

// 三条**远端会话**路由（W8：`web/app.py` 的 `/api/v1/remote/sessions` 那一族）。
//
//	POST /api/v1/remote/sessions                  开一条远端会话（异步，回 `bridge_id`）
//	GET  /api/v1/remote/sessions/{id}/events      事件流（SSE，`?after=` 补发；见 `sse_routes.go`）
//	POST /api/v1/remote/sessions/{id}/approve     跨连接审批桥（回传本机 UI 的裁决）
//	POST /api/v1/remote/sessions/{id}/stop        请求停止跟随
//
// 这一层只做**路由体**（请求体校验 + 状态码 + 文案），业务全在注入的钩子上（生产 = `internal/web`
// 的远端桥）。规矩不变：**没填钩子 → 端点不注册 → 404**（本轮三条钩子全部由生产装配接上）。
//
// 三条形状是契约（逐字照抄参考实现）：
//   - 拒绝形状是 `{"error": {"code": -32602, "message": …}}`（**不是** FastAPI 的 `{"detail": …}`）；
//   - 起会话缺 `connection`/`location` → **400**「需要 connection 与 location」；
//   - 目标不存在（注册表里没有这个名字）→ **404** + 注册表自己的原样文案；
//   - 会话 id 不认识 → **404**「没有这个远端会话：<id>」；审批缺 `request_id` → 400「需要 request_id」。
//
// ⚠ **这一族会真出网 / 真 ssh**（远端桥的编排线走 `internal/remote`）。所以：闸门按项目既有约定
// 挂在原语上（`remote.Env` 的 `ssh` 子进程入口），本层不新增闸门；真机验收 `acceptance/36` 只打
// **校验阶段就挡住**的那几条（缺字段 / 不存在的会话 id），一次 ssh 都不会起。

import (
	"net/http"
	"strings"
)

// RemoteRouteError 是"自带 HTTP 状态码 + JSON-RPC 错误码"的远端路由错误
// （对应参考实现的 `_RemoteStartError`：`code` 进 body、`status` 进状态码）。
type RemoteRouteError struct {
	Status  int
	Code    int
	Message string
}

func (e *RemoteRouteError) Error() string { return e.Message }

// HTTPStatus 让本包的 `httpStatusOf` 认出"这条错误自带状态码"。
func (e *RemoteRouteError) HTTPStatus() int { return e.Status }

// remoteError 按参考实现的形状写一条远端路由错误（`{"error": {code, message}}`）。
func remoteError(w http.ResponseWriter, status int, code int, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{
		"code": code, "message": message}})
}

// remoteSessionStart `POST /api/v1/remote/sessions`：在远端开会话（异步）。
//
// 返回 `{bridge_id, connection, location, mission}`，事件走下面的 SSE 桥。
// 参考实现只在**路由里**做两件事：取 `connection`/`location`（strip 后判空 → 400），
// 其余选项（`mission` / `auto_deploy` / `bootstrap` / `bundle` / `auto_allow_tier0`）
// 由桥的 `start(...)` 读 —— 所以这里把 body 原样交给钩子。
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

// remoteSessionApprove `POST /api/v1/remote/sessions/{bridge_id}/approve`：跨连接审批桥。
//
// **次序照抄参考实现**：先查桥（不认识 → 404），再看 `request_id`（缺 → 400）——
// 于是"不存在的桥 + 缺 request_id"回的是 404（不是 400）。
// 过期的 `request_id` → `{"resolved": false}`（**不报错**，与本地审批同一语义）。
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

// remoteBridgeFor 是四条远端路由共用的"桥存在性"判据（`RemoteEvents` 是桥的那条活流：
// 桥在 → 有流；桥不在 → 404）。抽出来只为一处口径（第 198 条：同一判据只有一个落点）。
func remoteBridgeFor(deps Deps, bridgeID string) bool {
	if deps.RemoteEvents == nil {
		return false
	}
	stream, ok := deps.RemoteEvents(bridgeID)
	return ok && stream != nil
}
