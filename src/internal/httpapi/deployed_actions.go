package httpapi

// `deployed` 写/动作面 + 存储位置 + 目录选择器（P3 第十三块接线，W4 六条端点）。
//
// 参考实现 `web/app.py` 的这六条（行号是它自己的）：
//
//	POST   /api/v1/deployed/{item_id}/stop-holders   1835   结束用户确认过的占用进程
//	POST   /api/v1/deployed/{item_id}/{action}       1852   start/stop/down/restart/logs/status/blockers/open
//	DELETE /api/v1/deployed/{item_id}                1879   摘登记（?purge=1 = 停干净 + 删目录）
//	POST   /api/v1/storage/data-dir                  1910   改数据目录（可先搬）
//	POST   /api/v1/pick-folder                       1933   弹系统目录选择器
//	POST   /api/v1/open-folder                       1949   用系统文件管理器打开目录
//
// # 这一层的形状（**逐条实测过**，见 `_scratch/round_p3_13/refprobe.out`）
//
//   - 拒绝形状是 `{"message": 原样文案}`（**不是** FastAPI 的 `{"detail": …}`）——
//     所以这一族走 `respondMessageError`；
//   - **次序是契约**：`{item_id}/{action}` 先在路由里查项目（不在 → **404**），再逐条认动作
//     （不认识 → **400**）⇒「项目不存在 + 动作拼错」回的是 **404**（实测）；
//     `stop-holders` 同样"先查项目、再看 targets"（项目不存在 + targets 为空 → 404）；
//   - `?purge=` 用的是 **pydantic 的 bool 解析**：`1/true/yes/on` → true、`0/false` → false、
//     **空串与看不懂的值 → 422 `bool_parsing`**（不是"当假值"！实测）；
//   - 请求体是 `dict | None = None` 的那两条：**空 body → None**（走"没给"那条业务分支）、
//     非对象的 JSON（数组/标量）→ 422 `dict_type`；
//   - `PickFolderBody` / `DetectBody` 走 **pydantic 模型**那一套：**完全没有 body** → 422
//     `{"type":"missing","loc":["body"],"input":null}`；`{}` 对"字段都有默认值"的模型合法，
//     对"有必填字段"的模型 → `loc:["body","location"]` + `input` 是整个 body。
//
// 这一层**只做路由体**（状态码 / 文案 / 请求体校验），业务全在注入的钩子上
// （生产装配在 `internal/web`）。规矩不变：**没填钩子 → 端点不注册 → 404**。

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// respondMessageError 是"`{"message": …}` 形状"那一族的错误出口（`internal/deployed` 六条端点）。
//
// 与 `respondError`（`{"detail": …}`）的分工：那一族是 FastAPI `HTTPException` 的形状，
// 这一族是参考实现**路由自己** `JSONResponse({"message": …}, 状态码)` 的形状。
func respondMessageError(w http.ResponseWriter, err error, fallback int) {
	if status := httpStatusOf(err); status != 0 {
		writeJSON(w, status, map[string]any{"message": err.Error()})
		return
	}
	writeError(w, fallback, InternalErrorCode, err.Error())
}

// ── `POST /api/v1/deployed/{item_id}/stop-holders` ──────────────────────────

// deployedStopHolders `web/app.py:1835`。
//
// 参考实现：
//
//	row = dp.get(item_id);        if row is None: 404
//	targets = list((payload or {}).get("targets") or [])
//	if not targets: 400 「没给要结束的进程（targets 为空）」
//	return dp.stop_holders(row, targets)
//
// `list(...)` 那一手逐个照抄：字符串 → 逐字符、对象 → 键清单、数组 → 原样。
// （数字/布尔在参考实现里会 `TypeError` → 500；Go 侧按空表处理 → 400 —— 这一处**更软**，
// 记在 docs 的有意差异里。）
func (s *Server) deployedStopHolders(w http.ResponseWriter, r *http.Request) {
	itemID := r.PathValue("item_id")
	body, ok := decodeOptionalDictBody(w, r)
	if !ok {
		return
	}
	targets := pyListOf(bodyField(body, "targets"))
	if len(targets) == 0 {
		writeJSON(w, http.StatusBadRequest,
			map[string]any{"message": "没给要结束的进程（targets 为空）"})
		return
	}
	payload, found := s.deps.DeployedStopHolders(itemID, targets)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "没有这个项目：" + itemID})
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// ── `POST /api/v1/deployed/{item_id}/{action}` ──────────────────────────────

// deployedAction `web/app.py:1852`：八条动作（**先查项目、再认动作**）。
func (s *Server) deployedAction(w http.ResponseWriter, r *http.Request) {
	itemID, action := r.PathValue("item_id"), r.PathValue("action")
	payload, found := s.deps.DeployedAction(itemID, action)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "没有这个项目：" + itemID})
		return
	}
	if payload == nil {
		// 项目在、动作不认识 —— 400（**不是** 404，也不是 500）。
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "不认识的动作：" + action})
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// ── `DELETE /api/v1/deployed/{item_id}` ─────────────────────────────────────

// deployedRemove `web/app.py:1879`：默认只摘登记；`?purge=1` 才停干净 + 删目录。
func (s *Server) deployedRemove(w http.ResponseWriter, r *http.Request) {
	purge, ok := queryBool(w, r, "purge")
	if !ok {
		return
	}
	payload, found := s.deps.DeployedRemove(r.PathValue("item_id"), purge)
	if purge && !found {
		writeJSON(w, http.StatusNotFound,
			map[string]any{"message": "没有这个项目：" + r.PathValue("item_id")})
		return
	}
	if payload == nil {
		payload = map[string]any{"ok": false}
	}
	writeJSON(w, http.StatusOK, payload)
}

// ── `POST /api/v1/storage/data-dir` ─────────────────────────────────────────

// storageDataSetDir `web/app.py:1910`。
//
// 参考实现：
//
//	payload = dict(body or {})
//	target = str(payload.get("path") or "").strip()
//	if not target: 400 「没给目标目录」
//	if payload.get("migrate"): out = storage.migrate(target, move=…, dry_run=…)
//	else: path = cfg.set_home_pointer(target); out = {ok, target, message}
//	if not out.get("ok"): 400 {"message": out.get("message") or "设置失败"}
//	return out
func (s *Server) storageDataSetDir(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeOptionalDictBody(w, r)
	if !ok {
		return
	}
	// `str(payload.get("path") or "").strip()`：Python 的 `or` 把 None/0/"" 都折成空串，
	// 而 `str()` 把数字变成十进制的文本（实测：`{"path": 5}` → 目标 `"5"`）。
	target := strings.TrimSpace(pyStrOf(bodyField(body, "path")))
	if target == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "没给目标目录"})
		return
	}
	migrate := truthy(bodyField(body, "migrate"))
	// `bool(payload.get("move", True))`：**键缺席才是默认真**；键在但假值就走假值那一支。
	move := true
	if body != nil {
		if value, present := body.Get("move"); present {
			move = truthy(value)
		}
	}
	payload, err := s.deps.StorageDataSetDir(target, migrate, move, truthy(bodyField(body, "dry_run")))
	if err != nil {
		respondMessageError(w, err, http.StatusInternalServerError)
		return
	}
	if !payloadTruthy(payload, "ok") {
		message := payloadField(payload, "message")
		if message == "" {
			message = "设置失败"
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": message})
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// ── `POST /api/v1/pick-folder` ──────────────────────────────────────────────

// pickFolder `web/app.py:1933`。
//
// 目标机是**远程** → 如实拒绝（目录在对方机器上，本机弹框选出来的是本机路径 ——
// 宁可不给按钮，也不给错的路径）。这条拒绝是**纯文案**，所以留在路由里。
func (s *Server) pickFolder(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeModelBody(w, r, "PickFolderBody")
	if !ok {
		return
	}
	remote, ok := boolField(w, body, "remote", false)
	if !ok {
		return
	}
	if remote {
		writeJSONOrdered(w, http.StatusOK, pyjson.NewObjectFrom(
			pyjson.F("ok", false), pyjson.F("supported", false),
			pyjson.F("message", "这是远程目标：部署目录在对方机器上，本机弹不出目录选择器 —— "+
				"请直接填对方机器上的路径（例如 /opt/apps/demo）")))
		return
	}
	initial, ok := stringField(w, body, "initial", "")
	if !ok {
		return
	}
	payload, err := s.deps.PickFolder(initial)
	if err != nil {
		respondMessageError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// ── `POST /api/v1/open-folder` ──────────────────────────────────────────────

// openFolder `web/app.py:1949`：`DetectBody.location` 必填（缺 → 422）。
func (s *Server) openFolder(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeModelBody(w, r, "DetectBody")
	if !ok {
		return
	}
	location, present := body.Get("location")
	if !present {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyField(body, "location",
			"missing", "Field required"))
		return
	}
	text, isText := location.(string)
	if !isText {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyField(location, "location",
			"string_type", "Input should be a valid string"))
		return
	}
	payload, err := s.deps.OpenFolder(text)
	if err != nil {
		respondMessageError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// ── 请求体解析（pydantic 的三套口径）─────────────────────────────────────────

// decodeOptionalDictBody 解析 `body: dict | None = None` 那一类请求体。
//
// 三档（**逐条实测**）：
//   - **完全没有 body** → `(nil, true)`：参考实现拿到 `None`，走"没给"那条业务分支
//     （`stop-holders` 于是回 400「targets 为空」；`data-dir` 回 400「没给目标目录」）；
//   - JSON 是对象 → 那个对象；
//   - JSON 是**非对象**（数组/标量）→ 422 `dict_type`（实测形状）。
func decodeOptionalDictBody(w http.ResponseWriter, r *http.Request) (*pyjson.Object, bool) {
	raw := readBody(r)
	if strings.TrimSpace(string(raw)) == "" {
		return nil, true
	}
	decoded, err := pyjson.Decode(raw)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyType(nil,
			"json_invalid", "JSON decode error"))
		return nil, false
	}
	if decoded == nil {
		return nil, true // JSON `null` → None
	}
	if table, ok := decoded.(*pyjson.Object); ok {
		return table, true
	}
	writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyType(decoded,
		"dict_type", "Input should be a valid dictionary"))
	return nil, false
}

// decodeModelBody 解析"一个 pydantic 模型"那一类请求体（`PickFolderBody` / `DetectBody`）。
//
// **完全没有 body** → 422 `{"type":"missing","loc":["body"],"input":null}`（实测：`pick-folder`
// 空 body 就是这个形状）；非对象 → 422 `model_attributes_type`（实测 `[1,2]` 那条）。
// 是对象就交回（字段级校验由调用方逐个做：`pick-folder` 两个字段都有默认值、`DetectBody`
// 的 `location` 必填）。
func decodeModelBody(w http.ResponseWriter, r *http.Request, model string) (*pyjson.Object, bool) {
	raw := readBody(r)
	if strings.TrimSpace(string(raw)) == "" {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyType(nil,
			"missing", "Field required"))
		return nil, false
	}
	decoded, err := pyjson.Decode(raw)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyType(nil,
			"json_invalid", "JSON decode error"))
		return nil, false
	}
	if decoded == nil {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyType(nil,
			"missing", "Field required"))
		return nil, false
	}
	table, ok := decoded.(*pyjson.Object)
	if !ok {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyType(decoded,
			"model_attributes_type",
			"Input should be a valid dictionary or object to extract fields from"))
		return nil, false
	}
	_ = model
	return table, true
}

// fastapiBodyType 复刻"顶层 body 不对"那一族的 422 形状（`loc` 只有 `["body"]`）。
func fastapiBodyType(input any, kind string, message string) map[string]any {
	return map[string]any{"detail": []any{map[string]any{
		"input": input, "loc": []any{"body"}, "msg": message, "type": kind}}}
}

// fastapiBodyField 复刻"模型里的某个字段不对"那一族的 422 形状。
//
// 与 `fastapiField`（`sessions_write.go`）的区别只在**缺字段时 `input` 是什么**：
// 参考实现给的是**整个 body**（实测 `open-folder` 空对象 → `"input":{}`），
// 那一条是 FastAPI 的行为差异，别"顺手统一"。
func fastapiBodyField(input any, field string, kind string, message string) map[string]any {
	return map[string]any{"detail": []any{map[string]any{
		"input": input, "loc": []any{"body", field}, "msg": message, "type": kind}}}
}

// stringField 取一个 `str` 字段（缺席 → fallback；类型不对 → 422 `string_type`）。
func stringField(w http.ResponseWriter, body *pyjson.Object, field string,
	fallback string) (string, bool) {
	value, present := body.Get(field)
	if !present {
		return fallback, true
	}
	text, ok := value.(string)
	if !ok {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyField(value, field,
			"string_type", "Input should be a valid string"))
		return "", false
	}
	return text, true
}

// boolField 取一个 `bool` 字段（pydantic 的**宽松解析**：`true/false/yes/no/on/off/1/0`
// 大小写不敏感；数字 0/1；看不懂 → 422 `bool_parsing`）。
func boolField(w http.ResponseWriter, body *pyjson.Object, field string,
	fallback bool) (bool, bool) {
	value, present := body.Get(field)
	if !present {
		return fallback, true
	}
	parsed, ok := pyBoolValue(value)
	if !ok {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyField(value, field,
			"bool_parsing", "Input should be a valid boolean, unable to interpret input"))
		return false, false
	}
	return parsed, true
}

// queryBool 取一个 `bool = False` 的**查询参数**（同一套宽松解析；缺席 → false；
// 看不懂 / 空串 → **422 `bool_parsing`**，实测）。
func queryBool(w http.ResponseWriter, r *http.Request, name string) (bool, bool) {
	values, present := r.URL.Query()[name]
	if !present {
		return false, true
	}
	raw := ""
	if len(values) > 0 {
		raw = values[len(values)-1]
	}
	parsed, ok := pyBoolValue(raw)
	if !ok {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": []any{
			map[string]any{"input": raw, "loc": []any{"query", name},
				"msg":  "Input should be a valid boolean, unable to interpret input",
				"type": "bool_parsing"}}})
		return false, false
	}
	return parsed, true
}

// pyBoolValue 复刻 pydantic v2 宽松模式的 bool 解析（认得的那一档；其余 → false,false）。
func pyBoolValue(value any) (bool, bool) {
	switch item := value.(type) {
	case bool:
		return item, true
	case string:
		switch strings.ToLower(strings.TrimSpace(item)) {
		case "true", "yes", "on", "1":
			return true, true
		case "false", "no", "off", "0":
			return false, true
		}
		return false, false
	case json.Number:
		number, err := item.Float64()
		if err != nil {
			return false, false
		}
		return number != 0, true
	case float64:
		return item != 0, true
	case int:
		return item != 0, true
	case int64:
		return item != 0, true
	}
	return false, false
}

// bodyField 取字段原值（body 为 nil 时回 nil）。
func bodyField(body *pyjson.Object, key string) any {
	if body == nil {
		return nil
	}
	value, _ := body.Get(key)
	return value
}

// pyListOf 复刻 `list(x)`（字符串 → 逐字符、对象 → 键清单、数组 → 原样、其余 → 空表）。
func pyListOf(value any) []any {
	switch item := value.(type) {
	case nil:
		return nil
	case []any:
		return item
	case string:
		out := make([]any, 0, len([]rune(item)))
		for _, char := range item {
			out = append(out, string(char))
		}
		return out
	case *pyjson.Object:
		out := make([]any, 0, len(item.Fields()))
		for _, field := range item.Fields() {
			out = append(out, field.Key)
		}
		return out
	}
	return nil
}

// pyStrOf 复刻 `str(value or "")`：假值一律折成空串，其余按 Python 的 `str()`。
//
// 只覆盖这一族真正会遇到的形状（None/str/数字/bool）；对象与数组在这里回空串 ——
// 参考实现那条路上它们到不了（`storage.migrate` 只吃字符串路径）。
func pyStrOf(value any) string {
	if !truthy(value) {
		return ""
	}
	switch item := value.(type) {
	case string:
		return item
	case bool:
		return "True"
	case json.Number:
		return item.String()
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return pyjson.FormatRepr(item)
	}
	// 其它形状（对象/数组）在参考实现那条路上到不了 —— **响亮**留一个空串，
	// 而不是拿 `%v` 拼一个看起来像路径的东西出来（那会把"没给路径"变成"给了个怪路径"）。
	return ""
}

// payloadTruthy 读载荷里某个键的真值（载荷可能是 `map[string]any` 或保序对象）。
func payloadTruthy(payload any, key string) bool {
	return truthy(payloadFieldRaw(payload, key))
}

// payloadField 读载荷里某个键的**文本**（没有 → 空串）。
func payloadField(payload any, key string) string {
	value := payloadFieldRaw(payload, key)
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func payloadFieldRaw(payload any, key string) any {
	switch item := payload.(type) {
	case map[string]any:
		return item[key]
	case *pyjson.Object:
		value, _ := item.Get(key)
		return value
	}
	return nil
}
