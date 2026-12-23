package httpapi

// 会话写接口 + 自检同步端点（P3 第六块接线）。
//
// 参考实现 `web/app.py` 的这六条：
//
//	POST   /api/sessions                      起一条会话（兼容旧前端）
//	POST   /api/sessions/{id}/cancel          停止
//	POST   /api/sessions/{id}/resume          续诊
//	POST   /api/sessions/{id}/approve         审批 / 预算回传
//	DELETE /api/sessions/{id}                 删记录 + 删目录
//	POST   /api/selfcheck                     部署前自检（同步版）
//
// 这一层只做**路由体**（请求体校验 + 状态码 + 文案），业务全在注入的钩子上
// （生产装配在 `internal/web`）。规矩不变：**没填钩子 → 端点不注册 → 404**。
//
// 三条形状是契约：
//   - 404 走 FastAPI 的 `{"detail": …}`（不是 `{"message": …}`）；
//   - 409 是"请求过期 / 会话在跑"（审批与预算各一句文案）；
//   - 请求体缺**必填字段** → 422（pydantic 的 `missing`），字段类型不对 → 422 `string_type`。

import (
	"net/http"
	"strings"

	"deployfix/src/internal/pyjson"
)

// statusError 是"自带 HTTP 状态码的业务错误"（`internal/web` 的 `*HTTPError` 满足它）。
//
// 为什么用接口而不是 import `internal/web`：`httpapi` 是**下层**，不能反向依赖装配层。
type statusError interface{ HTTPStatus() int }

// httpStatusOf 取业务错误自带的状态码（没带 → 0 = 走调用方的默认分工）。
func httpStatusOf(err error) int {
	if typed, ok := err.(statusError); ok {
		return typed.HTTPStatus()
	}
	return 0
}

// respondError 按参考实现的形状写一条业务错误：自带状态码 → `{"detail": 原样文案}`。
func respondError(w http.ResponseWriter, err error, fallback int) {
	if status := httpStatusOf(err); status != 0 {
		writeJSON(w, status, map[string]any{"detail": err.Error()})
		return
	}
	writeError(w, fallback, InternalErrorCode, err.Error())
}

// validateStringField 复刻 pydantic 对 `field: str` 的两条校验（缺 → missing；类型不对 →
// string_type），并回"strip 之后"的文本。`required=false` 时缺字段回默认值。
//
// 422 的键序与文案逐字照抄 FastAPI 的 `RequestValidationError`：
// `{"detail": [{"input": …, "loc": ["body", <field>], "msg": …, "type": …}]}`。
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

// sessionsCreate `POST /api/sessions`：起一条会话（`create_session`）。
//
// 逐条照抄：
//   - `location` 是必填 `str`（缺 → 422；不是字符串 → 422）；
//   - `location.strip()` 为空 → **400**「location 不能为空」（不是 422）；
//   - 部署要求非法（端口越界/目录被文件占）→ 400 + 原样文案（由装配层交回）。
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
	// v0.56.103（P1-⑤）：用户那句话的原文（可选）。界面「直接部署」档以前只发 location，
	// 整句会被就地丢掉（`normalizeLocationText` 判不出来就 `return ""`）—— 于是
	// "把前后端都部署好、数据库缓存一起配上"里**除了路径的部分**根本没进过系统。
	// 这里只是把它转交装配层（提取成 goal 要等 `location` 规范化之后）。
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

// sessionApprove `POST /api/sessions/{session_id}/approve`：审批与预算共用一条端点
// （`body.choice` 非空 = 预算检查点）。
//
// v0.56.77：可选 `body.selected`（字符串数组）= 用户在**计划审批卡**上勾选的交付单元。
// **不给 / 给空 ⇒ 一个字节都不记**（老客户端与 CLI / agentstdio 走的就是这条）。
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

// stringListField 取一个可选字符串数组字段（缺失 / 不是数组 / 元素不是字符串 ⇒ 跳过那一项）。
//
// 为什么**宽松**：这是界面独有的加法（v0.56.77），坏形状的输入不该让整条审批 500 ——
// 审批本身照常放行，只是"勾选"丢掉（退化成今天的行为）。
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

// sessionDelete `DELETE /api/sessions/{session_id}`：删记录与目录（**不动项目目录**）。
func (s *Server) sessionDelete(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.SessionDelete(r.PathValue("session_id"))
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// sessionAttach `POST /api/sessions/{session_id}/attach`（**Go 版新增**，用户第 2 条）。
//
// 校验口径**照抄** `sessionsCreate`：`location` 必填 `str`（缺 / 非字符串 → 422），
// `strip()` 之后为空 → **400**「location 不能为空」（不是 422）。
// 业务层的 404 / 409 / 400 由 `internal/web` 的 `*HTTPError` 带状态码交回。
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

// selfcheckRun `POST /api/selfcheck`：部署前自检（**同步版**；长操作走 `/start` + SSE）。
//
// `location` 可缺席（`str | None = None`）：不给就只做"与项目无关"的那几段。
// `fix` 默认 `true`（`body.fix` 缺席 → 开自动修复）。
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

// sessionRollbackPlan `GET /api/v1/sessions/{session_id}/rollback/preview`（2026-10-23）。
//
// 只读：交回「如果现在回滚，会恢复/删除哪些文件、服务那一侧会做什么、现在能不能跑」。
// 界面先拿它渲染确认清单，用户点「确认回滚」才走 `POST …/rollback`。
//
// 为什么要分成两条而不是给 `POST` 加个 `dry_run` 开关：dry_run 仍然是一条"看起来像写"的
// 请求，而这个面**真的只读**（没有请求体、没有副作用），用 GET 让缓存与语义都对得上。
func (s *Server) sessionRollbackPlan(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.SessionRollbackPlan(r.PathValue("session_id"))
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// sessionRollbackCheck `GET /api/v1/sessions/{session_id}/rollback/check`（v0.56.134）。
//
// 与 preview 同一类：只读、不要 `confirm`、闸门关着也能调（探测只连回环，不走子进程）。
func (s *Server) sessionRollbackCheck(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.SessionRollbackCheck(r.PathValue("session_id"))
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// sessionRollback `POST /api/v1/sessions/{session_id}/rollback`（**Go 版新增**，2026-10-23 R1）。
//
// 回滚的判据层（`agent.PerformRollback`）早就整份迁完了，但**生产调用点只有 CLI**；
// 界面上从前一个回滚入口都没有 —— 用户只能看着"已完成的写入不回滚"那行小字回到终端。
//
// **「破坏性动作必须显式点名」这条纪律就落在这里**（docs/dev/web-api.md §1）：
// 请求体不给 `{"confirm": true}` → 400 + 一句说清后果的话，**连钩子都不调**。
// 为什么确认放路由而不是业务层：CLI 也走同一个业务层，而"要不要用户点头"是**接口面**的事；
// 放两处 = 迟早有一天两处不一致。
func (s *Server) sessionRollback(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeOptionalDictBody(w, r)
	if !ok {
		return
	}
	// **按 pydantic 的 bool 解析**（`pyBoolValue`），不用 `truthy`：Python 的 `if "no":`
	// 是**真** —— 那句会把 `{"confirm": "no"}` 当成确认过（破坏性动作上是假结论）。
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
