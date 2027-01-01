package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

func respondMessageError(w http.ResponseWriter, err error, fallback int) {
	if status := httpStatusOf(err); status != 0 {
		writeJSON(w, status, map[string]any{"message": err.Error()})
		return
	}
	writeError(w, fallback, InternalErrorCode, err.Error())
}

// ── `POST /api/v1/deployed/{item_id}/stop-holders` ──────────────────────────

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

func (s *Server) deployedAction(w http.ResponseWriter, r *http.Request) {
	itemID, action := r.PathValue("item_id"), r.PathValue("action")
	payload, found := s.deps.DeployedAction(itemID, action)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "没有这个项目：" + itemID})
		return
	}
	if payload == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "不认识的动作：" + action})
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// ── `DELETE /api/v1/deployed/{item_id}` ─────────────────────────────────────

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

func (s *Server) storageDataSetDir(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeOptionalDictBody(w, r)
	if !ok {
		return
	}
	target := strings.TrimSpace(pyStrOf(bodyField(body, "path")))
	if target == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "没给目标目录"})
		return
	}
	migrate := truthy(bodyField(body, "migrate"))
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
		return nil, true
	}
	if table, ok := decoded.(*pyjson.Object); ok {
		return table, true
	}
	writeJSON(w, http.StatusUnprocessableEntity, fastapiBodyType(decoded,
		"dict_type", "Input should be a valid dictionary"))
	return nil, false
}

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

func fastapiBodyType(input any, kind string, message string) map[string]any {
	return map[string]any{"detail": []any{map[string]any{
		"input": input, "loc": []any{"body"}, "msg": message, "type": kind}}}
}

func fastapiBodyField(input any, field string, kind string, message string) map[string]any {
	return map[string]any{"detail": []any{map[string]any{
		"input": input, "loc": []any{"body", field}, "msg": message, "type": kind}}}
}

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
	return ""
}

// payloadTruthy 读载荷里某个键的真值（载荷可能是 `map[string]any` 或保序对象）。
func payloadTruthy(payload any, key string) bool {
	return truthy(payloadFieldRaw(payload, key))
}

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
