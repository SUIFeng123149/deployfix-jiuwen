package httpapi

// `POST /api/ask` —— 自然语言入口（参考实现 `web/app.py::ask`，P3 第十一块后半接线）。
//
// 这一层只做**路由体**（pydantic 那一半的字段校验 + 状态码 + 文案），业务全在注入的钩子上
// （生产装配 = `internal/web` 的 `Deps.Ask` → `web.Ask`）。规矩不变：
// **没填钩子 → 端点不注册 → 404**（`nilHookRoutes` 账本逐条断言）。
//
// 三条形状是契约，逐条照抄 FastAPI/pydantic：
//   - 请求体缺**必填字段** `text` → 422（pydantic 的 `missing`，`input` 是**整个 body 对象**）；
//   - `text` 不是字符串（含 `null`）→ 422 `string_type`；
//   - 四个可选字段（`project` / `template` / `deploy_dir` / `deploy_mode`，都是 `str | None`）
//     **`null` 合法**（= 没给）；给了别的类型 → 422 `string_type`；
//   - `params`（`dict[str, str]`）给了就必须是对象 → 否则 422 `dict_type`。
//   - 业务分支的 400 / 409 由钩子交回 `*web.HTTPError`（带状态码）→ `{"detail": 原样文案}`。

import (
	"net/http"

	"deployfix/src/internal/pyjson"
)

// ask `POST /api/ask`。
func (s *Server) ask(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	// `text: str`（必填）：缺 → 422 `missing`（**不是** 400 —— 400 是"给了但全是空白"那条）。
	if _, ok := validateStringField(w, body, "text", true, ""); !ok {
		return
	}
	for _, field := range []string{"project", "template", "deploy_dir", "deploy_mode"} {
		if !validateOptionalStringField(w, body, field) {
			return
		}
	}
	if value, present := body.Get("params"); present {
		if _, ok := value.(*pyjson.Object); !ok {
			writeJSON(w, http.StatusUnprocessableEntity,
				fastapiField(value, "params", "dict_type", "Input should be a valid dictionary"))
			return
		}
	}
	payload, err := s.deps.Ask(body)
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// validateOptionalStringField 复刻 pydantic 的 `field: str | None = None`：
// **缺席与 `null` 都合法**（= 没给），给了别的类型才是 422 `string_type`。
//
// 为什么不能直接用 `validateStringField(required=false)`：那一个把"键存在"就当成了"给了值"，
// 于是 `{"project": null}`（参考实现完全合法）会被判成 422 —— 一个只在真机上才看得见的
// 行为差异（Python 的 `str | None` 收 `None`）。
func validateOptionalStringField(w http.ResponseWriter, body *pyjson.Object, field string) bool {
	value, present := body.Get(field)
	if !present || value == nil {
		return true
	}
	if _, ok := value.(string); !ok {
		writeJSON(w, http.StatusUnprocessableEntity,
			fastapiField(value, field, "string_type", "Input should be a valid string"))
		return false
	}
	return true
}
