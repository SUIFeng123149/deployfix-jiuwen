package httpapi_test

// 第 2 条（前后端分离两仓）：两条新路由（`POST …/attach`、`GET …/components`）的**协议面**。
//
// 这一层只判"请求体校验 + 错误映射 + 参数怎么交给业务层"三件；判据本体在
// `internal/web/attach_internal_test.go`（真目录、真写盘）。
//
// 校验口径照抄 `POST /api/sessions`：缺字段 / 类型不对 → 422（FastAPI 形状）；
// `location.strip()` 为空 → **400**「location 不能为空」。

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
)

// attachStatusError 是"自带状态码的业务错误"的最小实现（就是 `*web.HTTPError` 那一档）。
type attachStatusError struct {
	status  int
	message string
}

func (e *attachStatusError) Error() string   { return e.message }
func (e *attachStatusError) HTTPStatus() int { return e.status }

type attachCall struct {
	sessionID string
	location  string
	role      string
	port      any
	deployDir any
	calls     int
}

func attachHandler(t *testing.T, call *attachCall, failure error) returner {
	t.Helper()
	return func(method string, path string, body string) *httptest.ResponseRecorder {
		handler := httpapi.New(httpapi.Deps{
			Version: "0.0.0-test",
			Token:   func() string { return "tok" },
			SessionAttach: func(sessionID string, location string, role string,
				deployDir any, port any) (any, error) {
				if call != nil {
					call.calls++
					call.sessionID, call.location, call.role = sessionID, location, role
					call.deployDir, call.port = deployDir, port
				}
				if failure != nil {
					return nil, failure
				}
				return pyjson.NewObjectFrom(
					pyjson.F("ok", true),
					pyjson.F("session_id", sessionID),
				), nil
			},
			SessionComponents: func(sessionID string) (any, error) {
				if failure != nil {
					return nil, failure
				}
				return pyjson.NewObjectFrom(
					pyjson.F("session_id", sessionID),
					pyjson.F("components", []any{}),
				), nil
			},
		}).Handler()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
}

type returner func(method string, path string, body string) *httptest.ResponseRecorder

func TestSessionAttachValidatesBody(t *testing.T) {
	post := attachHandler(t, &attachCall{}, nil)
	cases := []struct {
		name     string
		body     string
		status   int
		contains string
	}{
		{"缺 location", `{}`, 422, `"type":"missing"`},
		{"location 是空白", `{"location":"   "}`, 400, `"detail":"location 不能为空"`},
		{"location 类型不对", `{"location":123}`, 422, `"type":"string_type"`},
		{"role 类型不对", `{"location":"/x","role":5}`, 422, `"type":"string_type"`},
		{"body 不是对象", `[]`, 422, `"detail"`},
	}
	for _, item := range cases {
		recorder := post("POST", "/api/sessions/s1/attach", item.body)
		if recorder.Code != item.status {
			t.Errorf("%s：状态码应当是 %d，实际 %d（%s）",
				item.name, item.status, recorder.Code, recorder.Body.String())
			continue
		}
		if !strings.Contains(recorder.Body.String(), item.contains) {
			t.Errorf("%s：响应体里缺 %q：%s", item.name, item.contains, recorder.Body.String())
		}
	}
}

func TestSessionAttachPassesTheBodyThroughAndMapsStatus(t *testing.T) {
	call := &attachCall{}
	post := attachHandler(t, call, nil)
	recorder := post("POST", "/api/sessions/sabc/attach",
		`{"location":"https://github.com/x/yudao-ui-admin-vue3.git","role":"frontend","port":1024}`)
	if recorder.Code != 200 {
		t.Fatalf("正常一路应当 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	if call.calls != 1 || call.sessionID != "sabc" ||
		call.location != "https://github.com/x/yudao-ui-admin-vue3.git" ||
		call.role != "frontend" {
		t.Errorf("钩子收到的参数不对：%+v", call)
	}
	if fmt.Sprint(call.port) != "1024" {
		t.Errorf("port 应当原样交给业务层（1024），实际 %#v", call.port)
	}
	if !strings.Contains(recorder.Body.String(), `"ok":true`) {
		t.Errorf("响应体应当是业务层那份：%s", recorder.Body.String())
	}
	// 业务错误自带状态码 → `{"detail": 原样文案}`（与其它会话写接口同一形状）。
	failing := attachHandler(t, &attachCall{}, &attachStatusError{status: 409,
		message: "会话还在接入项目（还没拿到项目根），请稍后再接入组件"})
	failed := failing("POST", "/api/sessions/sabc/attach", `{"location":"/x"}`)
	if failed.Code != 409 {
		t.Errorf("自带状态码的业务错误应当原样透出（409），实际 %d：%s",
			failed.Code, failed.Body.String())
	}
	if !strings.Contains(failed.Body.String(), "会话还在接入项目") {
		t.Errorf("错误文案丢了：%s", failed.Body.String())
	}
	// 面板读组件清单那条路（GET）也走同一套错误映射。
	read := attachHandler(t, &attachCall{}, nil)
	got := read("GET", "/api/sessions/sabc/components", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), `"components":[]`) {
		t.Errorf("GET components 应当回空清单：%d %s", got.Code, got.Body.String())
	}
	missing := attachHandler(t, &attachCall{}, &attachStatusError{status: 404,
		message: "会话不存在"})
	if code := missing("GET", "/api/sessions/snope/components", "").Code; code != 404 {
		t.Errorf("不存在的会话应当 404，实际 %d", code)
	}
}
