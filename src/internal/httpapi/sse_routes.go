package httpapi

// 三条 SSE 活流的路由（P3 第一块接线）+ 自检任务的启动端点。
//
// 三条流的**未命中形状**是契约（http 金标逐字节冻住）：
//
//	GET /api/sessions/{session_id}/events         → 404 {"detail":"会话不存在"}
//	GET /api/selfcheck/{job_id}/events            → 404 {"detail":"自检任务不存在"}
//	GET /api/v1/remote/sessions/{bridge_id}/events → 404 {"error":{"code":-32602,
//	                                                      "message":"没有这个远端会话：<id>"}}
//
// 命中形状（**有限帧序列**）也进了 http 金标：regen 预置"已结束的队列 / 缓冲"，
// 于是"补发语义 + 帧字节"两侧可以逐条对账（详见 docs §13.1 的 SSE 口径）。

import (
	"net/http"

	"deployfix/src/internal/selfcheck"
)

// selfcheckGates 是自检这条路会碰到的三道闸门（**常量来自 `internal/selfcheck`，
// 不在这里重写字符串** —— 第 105 / 119 条：闸门按危险原语划，且同一道闸门只许有一个名字）。
var selfcheckGates = []GateSpec{
	{Env: selfcheck.EnvAllowSubprocess, What: "环境自检"},
	{Env: selfcheck.EnvAllowNetwork, What: "本地模型探测"},
	{Env: selfcheck.EnvAllowWrite, What: "自动修复写盘"},
}

// sessionEvents `GET /api/sessions/{session_id}/events`：会话事件流（SSE）。
//
// 只有**活会话**才有事件流 —— Agent 循环未迁时这里恒 404「会话不存在」（如实）。
// `Last-Event-ID` 是浏览器的标准重连头（参考实现从它取补发游标）。
func (s *Server) sessionEvents(w http.ResponseWriter, r *http.Request) {
	queue, ok := s.deps.SessionEvents(r.PathValue("session_id"))
	if !ok || queue == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "会话不存在"})
		return
	}
	writeEventStream(r.Context(), w, queue, r.Header.Get("Last-Event-ID"))
}

// selfcheckStart `POST /api/selfcheck/start`：起一个**临时会话**（不写 sessions.db、不进历史）。
//
// ⚠ **闸门审计是第一件事**：`selfcheck` 这条路会探容器 / 拉镜像 / 起 Docker Desktop，
// 所以闸门关着的每一项都先在活流里推一帧「未执行（闸门未开：…）」，
// 然后才轮到注入的工作体；工作体自己（= `_selfcheck_payload` 的 Go 版）还没迁 →
// 生产装配不填 `SelfcheckWork` → 端点整体不注册（404），绝不假装跑过。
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

// remoteEvents `GET /api/v1/remote/sessions/{bridge_id}/events`：远端会话的事件流（SSE）。
//
// 补发游标来自**查询参数 `?after=`**（不是 `Last-Event-ID` 头）—— 这条差异本身是契约。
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
