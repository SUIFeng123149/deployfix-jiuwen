package httpapi_test

// `POST /api/v1/sessions/{session_id}/rollback` 与它的只读预览 `GET …/rollback/preview`
// 的路由体判据（2026-10-23 R1 加了执行、同日补了预览）。
//
// 这一层只钉**接口面**的东西（业务判据在 `internal/web/sessionrollback.go`）：
//
//	① 它在 `/api/v1` ⇒ **必须带 token**（破坏性动作不走无鉴权的 `/api/*` 那一族）；
//	② 「破坏性动作必须显式点名」⇒ 不给 `{"confirm": true}` 就 400，**钩子一次都不调**；
//	③ 业务错误按自带状态码原样写出（`{"detail": …}`，FastAPI 形状）；
//	④ 成功时按**键序**写载荷（界面按键序读）。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
)

// statusError 是"自带状态码的业务错误"（`internal/web.HTTPError` 的最小同形）。
type statusError struct {
	status  int
	message string
}

func (e statusError) Error() string   { return e.message }
func (e statusError) HTTPStatus() int { return e.status }

func rollbackServer(t *testing.T, hook func(sessionID string) (any, error)) *httpapi.Server {
	t.Helper()
	return httpapi.New(httpapi.Deps{
		Version:         "0.0.0-test",
		Token:           func() string { return "tok" },
		SessionRollback: hook,
	})
}

func postRollback(t *testing.T, server *httpapi.Server, sessionID string, body string,
	withToken bool) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest("POST", "/api/v1/sessions/"+sessionID+"/rollback",
		strings.NewReader(body))
	if withToken {
		request.Header.Set("X-DeployFix-Token", "tok")
	}
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	return recorder
}

// ① token：不带就 401，带上才进得来。
func TestSessionRollbackRequiresTheToken(t *testing.T) {
	called := 0
	server := rollbackServer(t, func(string) (any, error) {
		called++
		return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil
	})
	recorder := postRollback(t, server, "s1", `{"confirm": true}`, false)
	if recorder.Code != 401 {
		t.Fatalf("`/api/v1` 的破坏性动作不带 token 必须 401，实际 %d：%s",
			recorder.Code, recorder.Body.String())
	}
	if called != 0 {
		t.Error("401 的请求不许真的去回滚")
	}
}

// ② 确认：不给 confirm 就 400，而且**钩子一次都不调**。
func TestSessionRollbackNeedsAnExplicitConfirm(t *testing.T) {
	called := 0
	server := rollbackServer(t, func(string) (any, error) {
		called++
		return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil
	})
	for _, body := range []string{"", "{}", `{"confirm": false}`, `{"confirm": "no"}`} {
		recorder := postRollback(t, server, "s1", body, true)
		if recorder.Code != 400 {
			t.Fatalf("body=%q 时应当 400，实际 %d：%s", body, recorder.Code,
				recorder.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("400 体应当是 JSON：%v", err)
		}
		detail, _ := payload["detail"].(string)
		if !strings.Contains(detail, "confirm") {
			t.Errorf("400 文案要点名怎么确认（body=%q）：%q", body, detail)
		}
		if !strings.Contains(detail, "破坏性动作") {
			t.Errorf("400 文案要说清后果（body=%q）：%q", body, detail)
		}
	}
	if called != 0 {
		t.Errorf("没确认就调了钩子 %d 次 —— 破坏性动作必须显式点名", called)
	}
}

// ③ 成功：会话 id 从路径取、载荷按键序写。
func TestSessionRollbackPassesTheSessionIDAndWritesOrderedPayload(t *testing.T) {
	seen := ""
	server := rollbackServer(t, func(sessionID string) (any, error) {
		seen = sessionID
		return pyjson.NewObjectFrom(
			pyjson.F("session_id", sessionID),
			pyjson.F("ok", true),
			pyjson.F("project_root", "/proj/demo"),
			pyjson.F("deploy_method", "local"),
			pyjson.F("lines", []any{"恢复: /proj/demo/a.yml", "注意：…"}),
		), nil
	})
	recorder := postRollback(t, server, "s42", `{"confirm": true}`, true)
	if recorder.Code != 200 {
		t.Fatalf("成功应当 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	if seen != "s42" {
		t.Errorf("会话 id 没从路径转过去：%q", seen)
	}
	if !strings.HasPrefix(recorder.Body.String(), `{"session_id":"s42","ok":true,`) {
		t.Errorf("载荷必须按声明的键序写：%s", recorder.Body.String())
	}
}

// ④ 业务错误：自带状态码 → 原样 409 + `{"detail": …}`（不是 500，也不是 `message`）。
func TestSessionRollbackMapsTheBusinessStatus(t *testing.T) {
	server := rollbackServer(t, func(string) (any, error) {
		return nil, statusError{status: 409, message: "会话回滚未执行（闸门未开：DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1）"}
	})
	recorder := postRollback(t, server, "s1", `{"confirm": true}`, true)
	if recorder.Code != 409 {
		t.Fatalf("业务错误自带的状态码必须原样写出，实际 %d：%s", recorder.Code,
			recorder.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("409 体应当是 JSON：%v", err)
	}
	if !strings.Contains(payload["detail"].(string), "闸门未开") {
		t.Errorf("文案必须原样带出（用户要知道开哪一道闸门）：%s", recorder.Body.String())
	}
}

// ⑤ 预览：GET、不要 body、不改任何东西 —— 但同样要 token。
func TestSessionRollbackPlanIsAReadOnlyGET(t *testing.T) {
	seen := ""
	server := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test",
		Token:   func() string { return "tok" },
		SessionRollbackPlan: func(sessionID string) (any, error) {
			seen = sessionID
			return pyjson.NewObjectFrom(pyjson.F("session_id", "s7"), pyjson.F("ok", true)), nil
		},
	})
	withoutToken := httptest.NewRecorder()
	server.Handler().ServeHTTP(withoutToken,
		httptest.NewRequest("GET", "/api/v1/sessions/s7/rollback/preview", nil))
	if withoutToken.Code != http.StatusUnauthorized {
		t.Fatalf("预览要 token，实际 %d：%s", withoutToken.Code, withoutToken.Body.String())
	}
	request := httptest.NewRequest("GET", "/api/v1/sessions/s7/rollback/preview", nil)
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("预览应当 200（无 body、无 confirm），实际 %d：%s",
			recorder.Code, recorder.Body.String())
	}
	if seen != "s7" {
		t.Errorf("路径里的会话 id 没传下去：%q", seen)
	}
	if !strings.HasPrefix(recorder.Body.String(), `{"session_id":"s7","ok":true`) {
		t.Errorf("载荷必须保序（界面按键序读）：%s", recorder.Body.String())
	}
}

// ⑥ 预览也走那四条业务状态码（这里验 409 一条，映射代码与 POST 共用）。
func TestSessionRollbackPlanMapsTheBusinessStatus(t *testing.T) {
	server := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test",
		Token:   func() string { return "tok" },
		SessionRollbackPlan: func(string) (any, error) {
			return nil, statusError{status: 409, message: "会话 s9 还在这台引擎里跑"}
		},
	})
	request := httptest.NewRequest("GET", "/api/v1/sessions/s9/rollback/preview", nil)
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("要 409，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "还在这台引擎里跑") {
		t.Errorf("原话要转给用户：%s", recorder.Body.String())
	}
}
