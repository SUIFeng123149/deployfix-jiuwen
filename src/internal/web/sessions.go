package web

import (
	"os"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/config"
	"deployfix/src/internal/gc"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/settings"
	"deployfix/src/internal/store"
)

type HTTPError struct {
	Status  int
	Message string
}

func (e *HTTPError) Error() string { return e.Message }

// HTTPStatus 让 `internal/httpapi` 认出"这条错误自带状态码"。
func (e *HTTPError) HTTPStatus() int { return e.Status }

// CouldNotStartSession 等三个哨兵错误便于调用方 `errors.As` 判类。
var (
	// ErrSessionNotFound 对应 `HTTPException(404, "会话不存在")`。
	ErrSessionNotFound = &HTTPError{Status: 404, Message: "会话不存在"}
	// ErrSessionRunning 对应删除接口那条 409。
	ErrSessionRunning = &HTTPError{Status: 409, Message: "会话正在运行，请先停止再删除"}
	// ErrStaleRequest 对应审批/预算"请求不存在或已过期"的 409。
	ErrStaleRequest = &HTTPError{Status: 409, Message: "审批请求不存在或已过期"}
	// ErrStaleBudgetRequest 对应预算那条 409。
	ErrStaleBudgetRequest = &HTTPError{Status: 409, Message: "预算请求不存在或已过期"}
	// ErrSessionEmptyLocation 对应 `HTTPException(400, "location 不能为空")`。
	ErrSessionEmptyLocation = &HTTPError{Status: 400, Message: "location 不能为空"}
)

type Workers struct {
	Home         string
	Runner       Runner
	Config       func() map[string]any
	NewSessionID func() string
	NewRequestID func() string
	// Stat 部署目录校验原语（`normalize_dir` 的 `exists/is_dir`）。
	Stat       StatFunc
	ExpandHome string
	// BaseDir `os.getcwd()`（`dopt.normalize(..., base_dir=os.getcwd())`）。
	BaseDir   string
	WriteFile func(path string, text string) error
	Now       func() time.Time

	mu    sync.Mutex
	items map[string]*LiveSession
	order []string
}

// NewWorkers 造一张空表。
func NewWorkers(home string) *Workers {
	return &Workers{Home: home, items: map[string]*LiveSession{}}
}

// SessionsDir 是 `<APP_DIR>/sessions`（会话目录的根）。
func (w *Workers) SessionsDir() string { return hostpath.Concat(w.Home, "sessions") }

// SessionDir 是单条会话的目录（`cfg.APP_DIR / "sessions" / session_id`）。
func (w *Workers) SessionDir(sessionID string) string {
	return hostpath.Concat(w.SessionsDir(), sessionID)
}

// DBPath 是会话库路径（`cfg.APP_DIR / "sessions.db"`）。
func (w *Workers) DBPath() string { return hostpath.Concat(w.Home, "sessions.db") }

// Get 取一条活会话（`_WORKERS.get(id)`）。
func (w *Workers) Get(sessionID string) (*LiveSession, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	session, present := w.items[sessionID]
	return session, present
}

func (w *Workers) Spawn(location string, mission string, options *pyjson.Object,
	deployMode string) (string, error) {
	config := map[string]any{}
	if w.Config != nil {
		config = w.Config()
	}
	deployModeValue, err := sessionDeployMode(deployMode, config)
	if err != nil {
		return "", err
	}
	sessionID := w.newSessionID()
	session := NewLiveSession(sessionID, location, mission, options, nil, config)
	session.DeployMode = deployModeValue
	session.NewRequestID = w.NewRequestID
	if w.Runner == nil {
		return "", &HTTPError{Status: 500,
			Message: "活会话没有装 Runner（引擎装配不全）"}
	}
	session.SetRunner(w.Runner)
	session.SubscribeBus()
	session.Start()
	w.mu.Lock()
	w.items[sessionID] = session
	w.order = append(w.order, sessionID)
	w.mu.Unlock()
	w.GC()
	return sessionID, nil
}

func (w *Workers) Resume(sessionID string) (*pyjson.Object, error) {
	return w.ResumeWithComponents(sessionID, nil, nil)
}

func (w *Workers) ResumeWithComponents(sessionID string, extra []*pyjson.Object,
	notices []string) (*pyjson.Object, error) {
	db, err := store.Open(w.DBPath())
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	record, err := db.Get(sessionID)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, ErrSessionNotFound
	}
	location, _ := record.Get("project_root")
	text, _ := location.(string)
	newID := w.newSessionID()
	config := map[string]any{}
	if w.Config != nil {
		config = w.Config()
	}
	session := NewLiveSession(newID, text, resumeMission(w, sessionID, record),
		pyjson.NewObject(), record, config)
	inherited := 0
	for _, item := range ReadComponents(w.SessionDir(sessionID)) {
		if component, ok := item.(*pyjson.Object); ok && session.SeedComponent(component) {
			inherited++
		}
	}
	for _, component := range extra {
		if session.SeedComponent(component) {
			inherited++
		}
	}
	if inherited > 0 {
		if err := w.saveComponents(newID, session.Components()); err != nil {
			return nil, err
		}
	}
	for _, notice := range notices {
		session.PushUserMessage(notice)
	}
	session.NewRequestID = w.NewRequestID
	mode, err := sessionDeployMode("", config)
	if err != nil {
		return nil, err
	}
	session.DeployMode = mode
	if w.Runner != nil {
		session.SetRunner(w.Runner)
	}
	session.SubscribeBus()
	if w.Runner != nil {
		session.Start()
	}
	w.mu.Lock()
	w.items[newID] = session
	w.order = append(w.order, newID)
	w.mu.Unlock()
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", newID),
		pyjson.F("resume_of", sessionID),
		pyjson.F("inherited_components", inherited),
	), nil
}

func resumeMission(w *Workers, sessionID string, record *pyjson.Object) string {
	if live, present := w.Get(sessionID); present && live.Mission != "" {
		return live.Mission
	}
	if record == nil {
		return ""
	}
	facts, _ := record.Get("facts")
	if obj, ok := facts.(*pyjson.Object); ok {
		return pyStrOr(objectField(obj, "mission"))
	}
	return ""
}

func (w *Workers) Cancel(sessionID string) (*pyjson.Object, error) {
	session, present := w.Get(sessionID)
	if !present {
		return nil, ErrSessionNotFound
	}
	session.Cancel()
	return pyjson.NewObjectFrom(pyjson.F("ok", true), pyjson.F("cancelling", true)), nil
}

func (w *Workers) Approve(sessionID string, reqID string, choice string,
	hasChoice bool, approved bool, selected []string) (*pyjson.Object, error) {
	session, present := w.Get(sessionID)
	if !present {
		return nil, ErrSessionNotFound
	}
	if hasChoice && choice != "" {
		if choice != "continue" && choice != "close" && choice != "stop" {
			return nil, &HTTPError{Status: 400,
				Message: "choice 只能是 continue | close | stop"}
		}
		if !session.ResolveBudget(reqID, choice) {
			return nil, ErrStaleBudgetRequest
		}
		return pyjson.NewObjectFrom(pyjson.F("ok", true), pyjson.F("choice", choice)), nil
	}
	session.SetApprovalSelection(reqID, selected)
	if !session.ResolveApproval(reqID, approved) {
		return nil, ErrStaleRequest
	}
	return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil
}

func (w *Workers) Delete(sessionID string) (*pyjson.Object, error) {
	if session, present := w.Get(sessionID); present && !session.Done() {
		return nil, ErrSessionRunning
	}
	db, err := store.Open(w.DBPath())
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	record, err := db.Get(sessionID)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, ErrSessionNotFound
	}
	if err := db.Delete(sessionID); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(w.SessionDir(sessionID))
	w.mu.Lock()
	delete(w.items, sessionID)
	w.order = removeString(w.order, sessionID)
	w.mu.Unlock()
	return pyjson.NewObjectFrom(
		pyjson.F("ok", true),
		pyjson.F("deleted", sessionID),
		pyjson.F("note", "会话记录与目录已删除；已沉淀的成功案例仍在知识库（kb）中"),
	), nil
}

func (w *Workers) List() ([]map[string]any, error) {
	db, err := store.Open(w.DBPath())
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.List(50)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		item := map[string]any{}
		for _, field := range row.Fields() {
			item[field.Key] = field.Value
		}
		created, _ := row.Get("created_at")
		updated, _ := row.Get("updated_at")
		item["duration"] = store.DurationText(created, updated)
		id := pyStrOr(item["id"])
		running, waiting := false, 0
		if session, present := w.Get(id); present && !session.Done() {
			running = true
			waiting = session.PendingCount()
			item["mission"] = session.Mission
		}
		item["running"] = running
		item["waiting"] = waiting
		days := w.detailDays()
		item["detail_days"] = days
		detail, until := DetailWindow(updated, days, w.now())
		item["detail"] = detail
		item["detail_until"] = until
		out = append(out, item)
	}
	return out, nil
}

func DetailWindow(updatedAt any, days int, now time.Time) (bool, string) {
	updated, ok := store.ParseISO(pyStrOr(updatedAt))
	if !ok {
		return true, ""
	}
	if days <= 0 {
		days = settings.DefaultHistoryDetailDays
	}
	until := updated.AddDate(0, 0, days)
	if now.After(until) {
		return false, ""
	}
	return true, until.UTC().Format("2006-01-02T15:04:05+00:00")
}

func (w *Workers) detailDays() int {
	cfg := map[string]any{}
	if w.Config != nil {
		cfg = w.Config()
	} else if loaded, err := config.LoadConfig(""); err == nil && loaded != nil {
		cfg = loaded
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	return settings.DetailDaysFor(cfg)
}

// now 是"现在"（测试可注入；生产走系统时钟）。
func (w *Workers) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now().UTC()
}

func (w *Workers) GC() {
	defer func() { _ = recover() }()
	db, err := store.Open(w.DBPath())
	if err != nil {
		return
	}
	defer func() { _ = db.Close() }()
	gc.PruneSessions(db, w.SessionsDir(), 20, 14, time.Now().UTC())
	known := map[string]bool{}
	if rows, err := db.List(1000); err == nil {
		for _, row := range rows {
			id, _ := row.Get("id")
			known[pyStrOr(id)] = true
		}
	}
	gc.PruneOrphanDirs(w.SessionsDir(), known, gc.OrphanMinAgeDays, time.Now().UTC())
}

// ── 内部 ───────────────────────────────────────────────────────────────────

func (w *Workers) newSessionID() string {
	if w.NewSessionID != nil {
		return w.NewSessionID()
	}
	return "s" + randomHex(10)
}

// NormalizeDeployOptions 是 `POST /api/sessions` 第 3 行那一步
// （`dopt.normalize({"deploy_dir":…, "port":…}, base_dir=os.getcwd())`）。
func (w *Workers) NormalizeDeployOptions(deployDir any, port any) (*pyjson.Object, error) {
	raw := pyjson.NewObjectFrom(pyjson.F("deploy_dir", deployDir), pyjson.F("port", port))
	return NormalizeOptions(raw, w.BaseDir, w.ExpandHome, w.Stat)
}

func TrimLocation(location string) string { return strings.TrimSpace(location) }

func sessionDeployMode(deployMode string, config map[string]any) (string, error) {
	if deployMode != "" {
		return Normalize(deployMode)
	}
	mode := ""
	if section, ok := config["deploy"].(map[string]any); ok {
		mode = pyStrOr(section["mode"])
	}
	return Normalize(mode)
}

func SessionDeployMode(deployMode string, config map[string]any) (string, error) {
	return sessionDeployMode(deployMode, config)
}
