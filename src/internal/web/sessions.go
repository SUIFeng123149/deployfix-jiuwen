package web

// 活会话表（参考实现 `web/app.py` 的 `_WORKERS` / `_spawn_session` / 五条会话写接口）。
//
// 这一层把"内存里的活会话"与"库里的历史会话"两条路缝在一起，返回的载荷**逐字照抄**
// 参考实现（`{"session_id": …}` / `{"ok": true, …}` / `{"detail": …}` 三种形状都有）。
//
// HTTP 状态码不在这里拼字符串：业务层交回 `*HTTPError`（带状态码 + 原样文案），
// 由 `internal/httpapi` 按 FastAPI 的 `{"detail": …}` 形状写出去。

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

// HTTPError 是"带 HTTP 状态码的业务错误"（路由据此选状态码 + 原样文案）。
//
// 三种形状在参考实现里都是 `HTTPException(status, detail)`：404「会话不存在」、
// 409「会话正在运行，请先停止再删除」/「审批请求不存在或已过期」、
// 400「choice 只能是 continue | close | stop」。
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

// Workers 是参考实现的 `_WORKERS`：进程内的活会话表。
//
// **它不是缓存**：`GET /api/sessions/{id}` 的三分支里，"活会话"这一支就是查它 ——
// 查得到就回实时状态（`LiveSession.Status()`），查不到才落到库/404。
type Workers struct {
	Home string
	// Runner 跑一条会话的实现（生产 = `RunSession(...)`；金标/单测喂假件）。
	Runner Runner
	// Config `_load_cfg()`（每次新会话都重新读，与参考实现一致）。
	Config func() map[string]any
	// NewSessionID `f"s{uuid.uuid4().hex[:10]}"`（nil → 真随机）。
	NewSessionID func() string
	// NewRequestID `uuid.uuid4().hex[:10]`（nil → 真随机）。
	NewRequestID func() string
	// Stat 部署目录校验原语（`normalize_dir` 的 `exists/is_dir`）。
	Stat StatFunc
	// Home 目录展开用的家目录（`~` → 真 HOME）。
	ExpandHome string
	// BaseDir `os.getcwd()`（`dopt.normalize(..., base_dir=os.getcwd())`）。
	BaseDir string
	// WriteFile 写盘原语（第 2 条：把组件清单落进 `<sessionDir>/attachments.json`；
	// nil → 与 `SystemOptions.WriteFile` 默认那条同形：建父目录 + 0644）。
	WriteFile func(path string, text string) error
	// Now "现在"（v0.56.184：「完整对话保留期」的判据要用；nil → 系统时钟 UTC）。
	Now func() time.Time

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

// Spawn 复刻 `_spawn_session(...)`：造会话 → 起 goroutine → 入表 → 回收 → 返回 id。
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

// Resume 复刻 `POST /api/sessions/{id}/resume`：以库里的会话为种子开一条新会话。
//
// v0.56.69（用户第 3 条 · 修缺陷 B2）：**继承组件清单** —— 读旧会话目录里的
// `attachments.json` 预置进新会话（`SeedComponent`），否则「我的项目」按 `session_id` 折叠时
// 前后端会**裂成两张卡**（`runSessionInner` 的 `componentList` 那条链本来就已经通了，
// 缺的就是"把清单读进来"这一步）。
func (w *Workers) Resume(sessionID string) (*pyjson.Object, error) {
	return w.ResumeWithComponents(sessionID, nil, nil)
}

// ResumeWithComponents 与 `Resume` 同一条路，另外把 `extra` 这些组件也预置进新会话
// （「完成后接入」用它：先续跑、再把新仓库接上，一次请求落定）、并按顺序喂 `notices` 这几条
// 用户消息（接入口那条固定文案就走这里 —— 新会话第一轮就会看到"还有一个仓库要一起部署"）。
//
// 响应在 `{session_id, resume_of}` 之上**加了两个加法键**（`inherited_components`）：
// 这条路由在 `http` 金标域里是 **uncovered**（"需要活会话"），所以加键不动任何冻结形状。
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
	// ① 继承旧会话盘上的组件清单（读不到就是空，不报错）② 再预置这次额外带进来的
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
	// 有组件才写新会话目录那一份（空清单一个字节都不写 ⇒ 没组件的续跑与今天**逐字节相同**）
	if inherited > 0 {
		if err := w.saveComponents(newID, session.Components()); err != nil {
			return nil, err
		}
	}
	for _, notice := range notices {
		session.PushUserMessage(notice)
	}
	session.NewRequestID = w.NewRequestID
	// `resume_session` 没给 `deploy_mode` → 走配置里的 `[deploy].mode`。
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

// resumeMission 给续跑会话找回原来的 `mission`（v0.56.95，用户 m14867 场景 · 缺陷②）。
//
// 为什么必须找回来：`mission` 是"这一轮收尾时回不回填 `deployed.json`"的**唯一**开关
// （`run.go:451`：`if session.Mission == "bringup" && opts.BackfillEnabled`）。续跑会话的
// mission 一直是空串 ⇒ **续跑那一轮永远不回填登记**，于是"完成后接入的组件"这一轮里
// 真跑过的启动命令永远写不进组件行（缺陷④的上游）。
//
// 取法两条，都不改签名（`Resume` 那条普通续跑路走同一条，取不到就是空串 = 老行为）：
//  1. 活会话还在内存里 —— `attachResumed` 走的就是这条路（它的 `finished` 本来就来自
//     `w.Get`），必然命中；
//  2. 引擎重启过、内存里没有 —— 从库里那条记录的 `facts.mission` 找（`run.go:631` 把
//     `mission` 写进了终局 payload，`store.Get` 把 payload 摊平成 `facts`）。
//
// 参考实现的 `resume_session` **不继承** mission（`web/app.py:2651` 没传）⇒ 这是 Go 侧的
// 有意分歧，登记在 `docs/dev/golden-snapshots.md` §5.3（`resume` 在 `http` 金标域里 uncovered）。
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

// Cancel 复刻 `POST /api/sessions/{id}/cancel` → `{"ok": true, "cancelling": true}`。
func (w *Workers) Cancel(sessionID string) (*pyjson.Object, error) {
	session, present := w.Get(sessionID)
	if !present {
		return nil, ErrSessionNotFound
	}
	session.Cancel()
	return pyjson.NewObjectFrom(pyjson.F("ok", true), pyjson.F("cancelling", true)), nil
}

// Approve 复刻 `POST /api/sessions/{id}/approve`：预算与审批共用一个端点。
//
// `selected` = 用户在**计划审批卡**上勾选的交付单元（v0.56.77，**界面独有的加法**）：
// 空 ⇒ 一个字都不记（CLI / agentstdio / 老客户端走这条 ⇒ 行为与今天逐字节相同）。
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
	// 先记勾选、再放行 —— 顺序反了 `RequestApproval` 就取不到（它醒来后立刻取走）。
	session.SetApprovalSelection(reqID, selected)
	if !session.ResolveApproval(reqID, approved) {
		return nil, ErrStaleRequest
	}
	return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil
}

// Delete 复刻 `DELETE /api/sessions/{id}`：删记录 + 删目录（**不动项目目录**）。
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

// List 复刻 `GET /api/sessions`：库里最近 50 条 + 三条现算字段
// （`duration` / `running` / `waiting`），v0.56.184 起再加三格
// （`detail_days` / `detail` / `detail_until`：这条会话还能不能打开完整对话）。
//
// `waiting` 就是"这条会话正在等你确认"的个数 —— 左侧 ⏳ 徽标读它（v0.56.42）。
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
		// v0.56.184（用户第 3 条）：**会话结束后不要马上变成回放态** —— 现算这一行还能不能
		// 打开「完整对话」。判据只有一条：结束（updated_at）之后 `history.detail_days` 天之内
		// 算"还在保留期"。界面据此决定点历史会话时给完整对话还是「摘要 + 回放」。
		//
		// 为什么在**服务端**算：用户可能在别的机器/刷新页面后打开，前端自己算会与引擎的
		// 配置漂移（设置页改的是 config.toml，读它的是这一层）。
		days := w.detailDays()
		item["detail_days"] = days
		detail, until := DetailWindow(updated, days, w.now())
		item["detail"] = detail
		item["detail_until"] = until
		out = append(out, item)
	}
	return out, nil
}

// DetailWindow 算「这条已结束的会话还能不能打开完整对话」。
//
// 起点用 `updated_at`（会话结束那一刻写的就是它）：`created_at` 对一条跑了三天的会话来说
// 会把保留期提前吃掉一大截，那与用户说的"完成后"不是一回事。
//
// 返回三格：`(true, "")=还在保留期内` / `(false, "")=已过保留期` / `(_, 到期时间)=保留期内且知道哪天到期`。
// 时间戳解析不了 ⇒ 按"还在保留期"算（宁可多给一次完整对话，也不要把旧会话一刀切成回放）。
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

// detailDays 现读「完整对话保留期」（`history.detail_days`）：设置页改完**不用重启**，
// 下一次拉列表就按新周期算（与 `session` 那一档的承诺同形）。
func (w *Workers) detailDays() int {
	cfg := map[string]any{}
	if w.Config != nil {
		cfg = w.Config()
	} else if loaded, err := config.LoadConfig(""); err == nil && loaded != nil {
		// `w.Config` 没接（单测/金标装配）时直接读配置层：默认值就是 7，不会把开关关掉。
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

// GC 复刻 `_gc_sessions()`：回收过期会话（目录 + DB）与孤儿目录（失败不阻塞创建）。
//
// 判据全在 `internal/gc` 里（P1 第四包已迁完）—— 这里只把"数据目录 + 会话库"接过去，
// **不重造回收判据**。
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

// TrimLocation 复刻 `body.location.strip()`（判空那条 400 用的是**strip 之后**的值）。
func TrimLocation(location string) string { return strings.TrimSpace(location) }

// sessionDeployMode 复刻 `SessionWorker.__init__` 那两行：
// `dm.normalize(deploy_mode) if deploy_mode else dm.normalize(app_cfg["deploy"].mode)`。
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

// SessionDeployMode 是上面那条规则的导出入口（装配层与金标重放共用同一份判据）。
func SessionDeployMode(deployMode string, config map[string]any) (string, error) {
	return sessionDeployMode(deployMode, config)
}
