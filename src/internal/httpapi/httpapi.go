package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"deployfix/src/internal/diag"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/settings"
	"deployfix/src/internal/store"
)

// ProtocolVersion 协议版本（`X-DeployFix-Token` 那一套 v1 面的版本号）。
const ProtocolVersion = 1

// AuthErrorCode 对应 `protocol.ErrorCode.AUTH`（JSON-RPC 风格的错误码）。
const AuthErrorCode = -32000

// InvalidParamsCode 对应 `protocol.ErrorCode.INVALID_PARAMS`。
const InvalidParamsCode = -32602

// InternalErrorCode 对应 `protocol.ErrorCode.INTERNAL`。
const InternalErrorCode = -32603

func isSettingsError(err error) bool {
	var settingsErr *settings.Error
	return errors.As(err, &settingsErr)
}

type Deps struct {
	// Version 引擎版本（`deployfix.__version__`）。
	Version string
	// ProtocolVersion 协议版本（默认 `ProtocolVersion`）。
	ProtocolVersion int
	Token           func() string
	// Footprint `storage.Footprint()`（`/api/v1/storage`）。
	Footprint func() map[string]any
	// CleanupTemp `storage.CleanupTemp(dryRun)`（`POST /api/v1/storage/cleanup`）。
	CleanupTemp func(dryRun bool) map[string]any
	// ListRemotes `connections.list_remotes()`（`/api/v1/connections`）。
	ListRemotes func() ([]map[string]any, error)
	// ListDeployed 已部署项目（`/api/v1/deployed`）。
	ListDeployed func() ([]map[string]any, error)
	ListSessions func() ([]map[string]any, error)
	// CollectSessions `gc.prune_sessions()` 那一套（`POST /api/sessions/gc`）。
	CollectSessions func() (map[string]any, error)
	// SettingsSnapshot `settings.snapshot()`（`GET /api/v1/settings`）。
	SettingsSnapshot       func() (map[string]any, error)
	SettingsApply          func(items any) (map[string]any, error)
	Capabilities           func(refresh bool) (any, error)
	ConnectionCapabilities func(local bool, timeout int, names []string) (map[string]any, error)
	MetaTemplates          func() ([]any, error)
	ContainerEnvSummary    func() any
	// Templates `GET /api/templates`：模板目录 + 每行的 `default_root`。
	Templates       func() ([]any, error)
	TemplatePreview func(key string) (any, error)
	LLMStatus       func() any
	LLMSetKey       func(apiKey, provider any) (any, error)

	LLMPresets func() any
	LLMModels  func(provider string, baseURL string, apiKey string) (any, error)
	LLMVerify  func(provider string) (any, error)
	Detect     func(location string) (any, error)
	Bundle     func() (any, error)
	// IndexHTML 首页静态文件路径（"" = 不提供 `/`）。
	IndexHTML string
	// PID 引擎自己的 pid（`/api/v1/protocol` 里如实报出去；0 = 用 os.Getpid）。
	PID int

	// Connections 连接写接口要的那组原语（`internal/connections` + 私钥导入 + 凭据库）。
	// 生产装配：`SystemConnections(cxDeps, gateEnv)`。
	Connections    *ConnectionsWiring
	Diagnostics    func(selfcheck bool, sessions int, anonymize bool) (*diag.Bundle, error)
	DeployedDetail func(itemID string) (map[string]any, bool)
	// Sessions 会话库句柄（`~/.deployfix/sessions.db`，`internal/store`）。
	Sessions       *store.Store
	SessionFiles   func(sessionID string) string
	LiveSession    func(sessionID string) (any, bool)
	SessionFacts   func(root string) (any, bool)
	SessionPending func(sessionID string) (any, bool)
	SessionEvents  func(sessionID string) (*EventQueue, bool)
	SelfcheckJobs  *ProgressJobs
	SelfcheckWork  func(location string, fix bool, progress func(string)) (any, error)
	RemoteEvents   func(bridgeID string) (*RemoteStream, bool)

	RemoteSessionStart   func(name string, location string, body *pyjson.Object) (any, error)
	RemoteSessionApprove func(bridgeID string, requestID string, allow bool) (any, error)
	RemoteSessionStop    func(bridgeID string) (any, error)
	GateEnv              func(string) string

	Jiuwen *JiuwenDeps

	SessionsCreate func(location string, mission string, deployMode string,
		deployDir any, port any, text string) (any, error)
	SessionCancel  func(sessionID string) (any, error)
	SessionResume  func(sessionID string) (any, error)
	SessionApprove func(sessionID string, reqID string, choice string,
		hasChoice bool, approved bool, selected []string) (any, error)
	SessionDelete func(sessionID string) (any, error)
	SessionAttach func(sessionID string, location string, role string,
		deployDir any, port any) (any, error)
	SessionComponents    func(sessionID string) (any, error)
	SessionRollback      func(sessionID string) (any, error)
	SessionRollbackPlan  func(sessionID string) (any, error)
	SessionRollbackCheck func(sessionID string) (any, error)
	SelfcheckRun         func(location string, fix bool) (any, error)

	Ask func(body *pyjson.Object) (any, error)

	DeployedStopHolders func(itemID string, targets []any) (any, bool)
	DeployedAction      func(itemID string, action string) (any, bool)
	DeployedRemove      func(itemID string, purge bool) (any, bool)
	StorageDataSetDir   func(target string, migrate bool, move bool, dryRun bool) (any, error)
	PickFolder          func(initial string) (any, error)
	OpenFolder          func(location string) (any, error)
}

// Server 是 HTTP 面（一个 `http.Handler`）。
type Server struct {
	deps Deps
	mux  *http.ServeMux
}

func New(deps Deps) *Server {
	if deps.ProtocolVersion == 0 {
		deps.ProtocolVersion = ProtocolVersion
	}
	server := &Server{deps: deps, mux: http.NewServeMux()}
	server.routes()
	return server
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/v1/health", s.health)
	s.mux.HandleFunc("GET /api/v1/protocol", s.protocol)
	if s.deps.Footprint != nil {
		s.mux.HandleFunc("GET /api/v1/storage", s.storage)
	}
	if s.deps.CleanupTemp != nil {
		s.mux.HandleFunc("POST /api/v1/storage/cleanup", s.storageCleanup)
	}
	if s.deps.ListRemotes != nil {
		s.mux.HandleFunc("GET /api/v1/connections", s.connections)
	}
	if s.deps.ListDeployed != nil {
		s.mux.HandleFunc("GET /api/v1/deployed", s.deployed)
	}
	if s.deps.ListSessions != nil {
		s.mux.HandleFunc("GET /api/sessions", s.sessions)
	}
	if s.deps.CollectSessions != nil {
		s.mux.HandleFunc("POST /api/sessions/gc", s.sessionsGC)
	}
	if s.deps.SettingsSnapshot != nil {
		s.mux.HandleFunc("GET /api/v1/settings", s.settings)
	}
	if s.deps.SettingsApply != nil {
		s.mux.HandleFunc("PATCH /api/v1/settings", s.settingsPatch)
	}
	if s.deps.Capabilities != nil {
		s.mux.HandleFunc("GET /api/v1/capabilities", s.capabilities)
	}
	if s.deps.ConnectionCapabilities != nil {
		s.mux.HandleFunc("GET /api/v1/connections/capabilities", s.connectionCapabilities)
	}
	if s.deps.MetaTemplates != nil && s.deps.ContainerEnvSummary != nil {
		s.mux.HandleFunc("GET /api/meta", s.meta)
	}
	if s.deps.Templates != nil {
		s.mux.HandleFunc("GET /api/templates", s.templates)
	}
	if s.deps.TemplatePreview != nil {
		s.mux.HandleFunc("GET /api/templates/{key}/preview", s.templatePreview)
	}
	if s.deps.LLMStatus != nil {
		s.mux.HandleFunc("GET /api/v1/llm", s.llmStatus)
	}
	if s.deps.LLMSetKey != nil {
		s.mux.HandleFunc("POST /api/v1/llm/key", s.llmSetKey)
	}
	// ── 用户第 3 条：预设 / 取模型 / 测试连接（补迁移）──────────────────────
	if s.deps.LLMPresets != nil {
		s.mux.HandleFunc("GET /api/v1/llm/presets", s.llmPresets)
	}
	if s.deps.LLMModels != nil {
		s.mux.HandleFunc("POST /api/v1/llm/models", s.llmModels)
	}
	if s.deps.LLMVerify != nil {
		s.mux.HandleFunc("POST /api/v1/llm/verify", s.llmVerify)
	}
	if s.deps.Detect != nil {
		s.mux.HandleFunc("POST /api/v1/detect", s.detect)
	}
	if s.deps.Bundle != nil {
		s.mux.HandleFunc("GET /api/v1/remote/bundle", s.remoteBundle)
	}
	if s.deps.Connections != nil {
		s.mux.HandleFunc("POST /api/v1/connections", s.connectionsCreate)
		s.mux.HandleFunc("PATCH /api/v1/connections/{name}", s.connectionsUpdate)
		s.mux.HandleFunc("DELETE /api/v1/connections/{name}", s.connectionsRemove)
		s.mux.HandleFunc("POST /api/v1/connections/{name}/probe", s.connectionsProbe)
	}
	if s.deps.Diagnostics != nil {
		s.mux.HandleFunc("GET /api/v1/diagnostics", s.diagnostics)
	}
	if s.deps.DeployedDetail != nil {
		s.mux.HandleFunc("GET /api/v1/deployed/{item_id}", s.deployedDetail)
	}
	if s.deps.Sessions != nil || s.deps.LiveSession != nil {
		s.mux.HandleFunc("GET /api/sessions/{session_id}", s.sessionDetail)
	}
	if s.deps.SessionPending != nil {
		s.mux.HandleFunc("GET /api/sessions/{session_id}/pending", s.sessionPending)
	}
	if s.deps.SessionFiles != nil {
		s.mux.HandleFunc("GET /api/sessions/{session_id}/transcript", s.sessionTranscript)
		s.mux.HandleFunc("GET /api/sessions/{session_id}/tool-output/{index}", s.sessionToolOutput)
	}
	if s.deps.SessionEvents != nil {
		s.mux.HandleFunc("GET /api/sessions/{session_id}/events", s.sessionEvents)
	}
	if s.deps.SelfcheckJobs != nil && s.deps.SelfcheckWork != nil {
		s.mux.HandleFunc("POST /api/selfcheck/start", s.selfcheckStart)
	}
	if s.deps.SelfcheckJobs != nil {
		s.mux.HandleFunc("GET /api/selfcheck/{job_id}/events", s.selfcheckEvents)
	}
	if s.deps.RemoteEvents != nil {
		s.mux.HandleFunc("GET /api/v1/remote/sessions/{bridge_id}/events", s.remoteEvents)
	}
	if s.deps.RemoteSessionStart != nil && s.deps.RemoteEvents != nil {
		s.mux.HandleFunc("POST /api/v1/remote/sessions", s.remoteSessionStart)
	}
	if s.deps.RemoteSessionApprove != nil && s.deps.RemoteEvents != nil {
		s.mux.HandleFunc("POST /api/v1/remote/sessions/{bridge_id}/approve", s.remoteSessionApprove)
	}
	if s.deps.RemoteSessionStop != nil && s.deps.RemoteEvents != nil {
		s.mux.HandleFunc("POST /api/v1/remote/sessions/{bridge_id}/stop", s.remoteSessionStop)
	}
	if s.deps.SessionsCreate != nil {
		s.mux.HandleFunc("POST /api/sessions", s.sessionsCreate)
	}
	if s.deps.SessionCancel != nil {
		s.mux.HandleFunc("POST /api/sessions/{session_id}/cancel", s.sessionCancel)
	}
	if s.deps.SessionResume != nil {
		s.mux.HandleFunc("POST /api/sessions/{session_id}/resume", s.sessionResume)
	}
	if s.deps.SessionApprove != nil {
		s.mux.HandleFunc("POST /api/sessions/{session_id}/approve", s.sessionApprove)
	}
	if s.deps.SessionDelete != nil {
		s.mux.HandleFunc("DELETE /api/sessions/{session_id}", s.sessionDelete)
	}
	// ── 第 2 条（前后端分离两仓）：接入组件 + 读组件清单 ──────────────────────
	if s.deps.SessionAttach != nil {
		s.mux.HandleFunc("POST /api/sessions/{session_id}/attach", s.sessionAttach)
	}
	if s.deps.SessionComponents != nil {
		s.mux.HandleFunc("GET /api/sessions/{session_id}/components", s.sessionComponents)
	}
	// ── 2026-10-23（R1）：会话回滚入口（`/api/v1`：破坏性动作必须带 token）──────────
	if s.deps.SessionRollbackPlan != nil {
		s.mux.HandleFunc("GET /api/v1/sessions/{session_id}/rollback/preview", s.sessionRollbackPlan)
	}
	if s.deps.SessionRollbackCheck != nil {
		s.mux.HandleFunc("GET /api/v1/sessions/{session_id}/rollback/check", s.sessionRollbackCheck)
	}
	if s.deps.SessionRollback != nil {
		s.mux.HandleFunc("POST /api/v1/sessions/{session_id}/rollback", s.sessionRollback)
	}
	if s.deps.SelfcheckRun != nil {
		s.mux.HandleFunc("POST /api/selfcheck", s.selfcheckRun)
	}
	if s.deps.Ask != nil {
		s.mux.HandleFunc("POST /api/ask", s.ask)
	}
	if s.deps.DeployedStopHolders != nil {
		s.mux.HandleFunc("POST /api/v1/deployed/{item_id}/stop-holders", s.deployedStopHolders)
	}
	if s.deps.DeployedAction != nil {
		s.mux.HandleFunc("POST /api/v1/deployed/{item_id}/{action}", s.deployedAction)
	}
	if s.deps.DeployedRemove != nil {
		s.mux.HandleFunc("DELETE /api/v1/deployed/{item_id}", s.deployedRemove)
	}
	if s.deps.StorageDataSetDir != nil {
		s.mux.HandleFunc("POST /api/v1/storage/data-dir", s.storageDataSetDir)
	}
	if s.deps.PickFolder != nil {
		s.mux.HandleFunc("POST /api/v1/pick-folder", s.pickFolder)
	}
	if s.deps.OpenFolder != nil {
		s.mux.HandleFunc("POST /api/v1/open-folder", s.openFolder)
	}
	if s.deps.Jiuwen != nil {
		s.mux.HandleFunc("GET /api/v1/jiuwen/status", s.jiuwenStatus)
		s.mux.HandleFunc("GET /api/v1/jiuwen/runs/{run_id}/status",
			s.jiuwenRunStatus)
		s.mux.HandleFunc("POST /api/v1/jiuwen/probe", s.jiuwenProbe)
		s.mux.HandleFunc("POST /api/v1/jiuwen/start", s.jiuwenStart)
		s.mux.HandleFunc("GET /api/v1/jiuwen/events", s.jiuwenEvents)
		s.mux.HandleFunc("GET /api/v1/jiuwen/runs/{run_id}/events",
			s.jiuwenRunEvents)
	}
	if s.deps.IndexHTML != "" {
		s.mux.HandleFunc("GET /{$}", s.index)
	}
	s.mux.HandleFunc("/", s.notFound)
}

// Handler 整个 HTTP 面（含 v1 鉴权中间件）。
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// serve 是 v1 鉴权中间件 + 路由（照抄 `@app.middleware("http")` 的判据）。
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if strings.HasPrefix(path, "/api/v1") && !strings.HasSuffix(path, "/health") {
		expected := s.token()
		supplied := r.Header.Get("X-DeployFix-Token")
		if supplied == "" {
			supplied = r.URL.Query().Get("token")
		}
		if expected != "" && supplied != expected {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"code": AuthErrorCode,
					"message": "缺少或错误的 X-DeployFix-Token"}})
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

// ── 端点 ─────────────────────────────────────────────────────────────────────

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.deps.Version,
		"protocol": s.deps.ProtocolVersion})
}

func (s *Server) protocol(w http.ResponseWriter, _ *http.Request) {
	pid := s.deps.PID
	if pid == 0 {
		pid = os.Getpid()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"protocol":  s.deps.ProtocolVersion,
		"transport": []any{"http+sse", "stdio"},
		"methods": []any{"hello", "capabilities", "ping", "session.start", "session.stop",
			"session.list", "session.replay", "approval.resolve", "selfcheck"},
		"engine": map[string]any{"version": s.deps.Version, "pid": pid},
	})
}

func (s *Server) storage(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.deps.Footprint())
}

func (s *Server) storageCleanup(w http.ResponseWriter, r *http.Request) {
	dryRun := false
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err == nil && body != nil {
		dryRun = truthy(body["dry_run"])
	}
	writeJSON(w, http.StatusOK, s.deps.CleanupTemp(dryRun))
}

func (s *Server) connections(w http.ResponseWriter, _ *http.Request) {
	rows, err := s.deps.ListRemotes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, -32603, err.Error())
		return
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": rows})
}

func (s *Server) deployed(w http.ResponseWriter, _ *http.Request) {
	rows, err := s.deps.ListDeployed()
	if err != nil {
		writeError(w, http.StatusInternalServerError, -32603, err.Error())
		return
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deployed": rows})
}

func (s *Server) sessions(w http.ResponseWriter, _ *http.Request) {
	rows, err := s.deps.ListSessions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, -32603, err.Error())
		return
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) sessionsGC(w http.ResponseWriter, _ *http.Request) {
	payload, err := s.deps.CollectSessions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, -32603, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) settings(w http.ResponseWriter, _ *http.Request) {
	payload, err := s.deps.SettingsSnapshot()
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["version"] = s.deps.Version
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) settingsPatch(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body == nil {
		body = map[string]any{}
	}
	result, err := s.deps.SettingsApply(body["items"])
	if err != nil {
		if isSettingsError(err) {
			writeError(w, http.StatusBadRequest, InvalidParamsCode, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	payload, snapErr := s.deps.SettingsSnapshot()
	if snapErr != nil || payload == nil {
		payload = map[string]any{}
	}
	payload["result"] = result
	payload["version"] = s.deps.Version
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) capabilities(w http.ResponseWriter, r *http.Request) {
	refresh := fastapiBool(r.URL.Query().Get("refresh"))
	payload, err := s.deps.Capabilities(refresh)
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) connectionCapabilities(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	local := true
	if raw := query.Get("local"); raw != "" {
		local = fastapiBool(raw)
	}
	timeout := 30
	if raw := query.Get("timeout"); raw != "" {
		if parsed, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			timeout = parsed
		}
	}
	var names []string
	if values, present := query["name"]; present {
		names = append([]string{}, values...)
	}
	payload, err := s.deps.ConnectionCapabilities(local, timeout, names)
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	http.ServeFile(w, r, s.deps.IndexHTML)
}

// ── 入口清单 / 组件模板（`web/app.py` 的 `/api/meta` / `/api/templates*`）─────────

var (
	metaEntries = []any{
		pyjson.NewObjectFrom(
			pyjson.F("key", "ask"), pyjson.F("title", "自然语言"), pyjson.F("icon", "✦"),
			pyjson.F("hint", "一句话说清要做什么，自动判定部署 / 体检 / 排障")),
		pyjson.NewObjectFrom(
			pyjson.F("key", "templates"), pyjson.F("title", "组件模板"), pyjson.F("icon", "📦"),
			pyjson.F("hint", "一键生成可部署工程（flink / kafka / redis / nginx …）")),
		pyjson.NewObjectFrom(
			pyjson.F("key", "remotes"), pyjson.F("title", "远程目标"), pyjson.F("icon", "🖧"),
			pyjson.F("hint", "多台服务器：能力矩阵、远程部署、跨连接审批（deployfix remote 的图形版）")),
		pyjson.NewObjectFrom(
			pyjson.F("key", "settings"), pyjson.F("title", "设置"), pyjson.F("icon", "⚙"),
			pyjson.F("hint", "模型（名称/密钥/超时）、部署方式、自检开关、审批档位与更新通道")),
	}
	metaAdvanced = []any{
		pyjson.NewObjectFrom(pyjson.F("key", "auto"), pyjson.F("title", "自动判定"),
			pyjson.F("hint", "由 Agent 判定意图（推荐）")),
		pyjson.NewObjectFrom(pyjson.F("key", "deploy"), pyjson.F("title", "强制部署"),
			pyjson.F("hint", "直接走部署托底（mission=bringup）")),
		pyjson.NewObjectFrom(pyjson.F("key", "diagnose"), pyjson.F("title", "强制排障"),
			pyjson.F("hint", "直接走排障诊断（mission=\"\"）")),
	}
	metaSessionKinds = pyjson.NewObjectFrom(
		pyjson.F("persistent", "部署 / 排障：入库、进历史、可续诊与回放"),
		pyjson.F("transient", "环境自检：独立临时会话，完成即销毁、不进入历史"),
		pyjson.F("browse", "点历史会话：只读浏览 + 回放，需要继续时点「续诊」开新会话"),
	)
	metaCapabilities = pyjson.NewObjectFrom(
		pyjson.F("llm_stream", true), pyjson.F("events", true), pyjson.F("selfcheck", true),
		pyjson.F("approval", true), pyjson.F("replay", true), pyjson.F("settings", true),
	)
)

func (s *Server) meta(w http.ResponseWriter, _ *http.Request) {
	templates, err := s.deps.MetaTemplates()
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if templates == nil {
		templates = []any{}
	}
	writeJSONOrdered(w, http.StatusOK, pyjson.NewObjectFrom(
		pyjson.F("version", s.deps.Version),
		pyjson.F("entries", metaEntries),
		pyjson.F("advanced", metaAdvanced),
		pyjson.F("session_kinds", metaSessionKinds),
		pyjson.F("templates", templates),
		pyjson.F("container_env", s.deps.ContainerEnvSummary()),
		pyjson.F("capabilities", metaCapabilities),
	))
}

// templates `GET /api/templates`：模板目录（每行带 `default_root`，前端预填部署目录）。
func (s *Server) templates(w http.ResponseWriter, _ *http.Request) {
	rows, err := s.deps.Templates()
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if rows == nil {
		rows = []any{}
	}
	writeJSONOrdered(w, http.StatusOK, rows)
}

// templatePreview `GET /api/templates/{key}/preview`：按默认参数只渲染不落盘。
func (s *Server) templatePreview(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.TemplatePreview(r.PathValue("key"))
	if err != nil {
		if isTemplateNotFound(err) {
			writeJSON(w, http.StatusNotFound, map[string]any{"detail": err.Error()})
			return
		}
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func isTemplateNotFound(err error) bool {
	var notFound *intake.ErrTemplateNotFound
	return errors.As(err, &notFound)
}

func (s *Server) llmStatus(w http.ResponseWriter, _ *http.Request) {
	payload := s.deps.LLMStatus()
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) llmSetKey(w http.ResponseWriter, r *http.Request) {
	var body *pyjson.Object
	if decoded, err := pyjson.DecodeObject(readBody(r)); err == nil {
		body = decoded
	}
	var apiKey, provider any
	if body != nil {
		apiKey, _ = body.Get("api_key")
		provider, _ = body.Get("provider")
	}
	payload, err := s.deps.LLMSetKey(apiKey, provider)
	if err != nil {
		var invalid *llm.InvalidKeyError
		if errors.As(err, &invalid) {
			writeError(w, http.StatusBadRequest, InvalidParamsCode, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func readBody(r *http.Request) []byte {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil
	}
	return data
}

// ── 用户第 3 条：预设表 / 取模型 / 测试连接（补迁移）──────────────────────────

func (s *Server) llmPresets(w http.ResponseWriter, _ *http.Request) {
	payload := s.deps.LLMPresets()
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) llmModels(w http.ResponseWriter, r *http.Request) {
	var body *pyjson.Object
	if decoded, err := pyjson.DecodeObject(readBody(r)); err == nil {
		body = decoded
	}
	provider, baseURL, apiKey := "", "", ""
	if body != nil {
		var ok bool
		provider, ok = validateStringField(w, body, "provider", false, "")
		if !ok {
			return
		}
		baseURL, ok = validateStringField(w, body, "base_url", false, "")
		if !ok {
			return
		}
		apiKey, ok = validateStringField(w, body, "api_key", false, "")
		if !ok {
			return
		}
	}
	payload, err := s.deps.LLMModels(provider, baseURL, apiKey)
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) llmVerify(w http.ResponseWriter, r *http.Request) {
	var body *pyjson.Object
	if decoded, err := pyjson.DecodeObject(readBody(r)); err == nil {
		body = decoded
	}
	provider := ""
	if body != nil {
		var ok bool
		provider, ok = validateStringField(w, body, "provider", false, "")
		if !ok {
			return
		}
	}
	payload, err := s.deps.LLMVerify(provider)
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func (s *Server) detect(w http.ResponseWriter, r *http.Request) {
	body, err := pyjson.DecodeObject(readBody(r))
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiValidation(nil,
			"json_invalid", "JSON decode error"))
		return
	}
	value, present := body.Get("location")
	if !present {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiValidation(body,
			"missing", "Field required"))
		return
	}
	location, ok := value.(string)
	if !ok {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiValidation(value,
			"string_type", "Input should be a valid string"))
		return
	}
	payload, err := s.deps.Detect(location)
	if err != nil {
		if isDetectRejection(err) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
			return
		}
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func isDetectRejection(err error) bool {
	var bad *intake.DetectBadLocationError
	var failed *intake.DetectFailedError
	return errors.As(err, &bad) || errors.As(err, &failed)
}

func (s *Server) remoteBundle(w http.ResponseWriter, _ *http.Request) {
	payload, err := s.deps.Bundle()
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func fastapiValidation(input any, kind, message string) map[string]any {
	return map[string]any{"detail": []any{map[string]any{
		"input": input,
		"loc":   []any{"body", "location"},
		"msg":   message,
		"type":  kind,
	}}}
}

func (s *Server) notFound(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func (s *Server) token() string {
	if s.deps.Token == nil {
		return ""
	}
	return s.deps.Token()
}

func writeError(w http.ResponseWriter, status, code int, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code,
		"message": message}})
}

// writeJSON 与 Starlette 的 `JSONResponse` 同形：紧凑分隔符 + `ensure_ascii=False`。
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	text, err := compactJSON(payload)
	if err != nil {
		text = "{}"
	}
	_, _ = w.Write([]byte(text))
}

func writeJSONOrdered(w http.ResponseWriter, status int, payload any) {
	text, err := pyjson.SerializeCompact(payload)
	if err != nil {
		writeJSON(w, status, payload)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(text))
}

func compactJSON(payload any) (string, error) {
	buffer := &bytes.Buffer{}
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(convert(payload)); err != nil {
		return "", err
	}
	return strings.TrimRight(buffer.String(), "\n"), nil
}

func convert(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = convert(field.Value)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, entry := range item {
			out[key] = convert(entry)
		}
		return out
	case []map[string]any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, convert(entry))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, convert(entry))
		}
		return out
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return number
		}
		if number, err := item.Float64(); err == nil {
			return number
		}
		return item.String()
	}
	return value
}

func truthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != "" && item != "0" && !strings.EqualFold(item, "false")
	case float64:
		return item != 0
	case json.Number:
		number, err := strconv.ParseFloat(item.String(), 64)
		return err == nil && number != 0
	}
	return true
}

func fastapiBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// AuthError 便于调用方判类型（本包不导出自定义错误，只用它做文档）。
var AuthError = errors.New("缺少或错误的 X-DeployFix-Token")
