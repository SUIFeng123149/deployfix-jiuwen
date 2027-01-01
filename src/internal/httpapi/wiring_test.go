package httpapi_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"deployfix/src/internal/httpapi"
)

var nilHookRoutes = []struct{ method, path string }{
	{"GET", "/api/v1/storage"},
	{"POST", "/api/v1/storage/cleanup"},
	{"GET", "/api/v1/connections"},
	{"GET", "/api/v1/deployed"},
	{"GET", "/api/sessions"},
	{"POST", "/api/sessions/gc"},
	{"GET", "/api/v1/settings"},
	{"PATCH", "/api/v1/settings"},
	{"GET", "/api/v1/capabilities"},
	{"GET", "/api/v1/connections/capabilities"},
	{"GET", "/api/meta"},
	{"GET", "/api/templates"},
	{"GET", "/api/templates/{key}/preview"},
	{"GET", "/api/v1/llm"},
	{"POST", "/api/v1/llm/key"},
	// ── 用户第 3 条（预设 / 取模型 / 测试连接补迁移）──
	{"GET", "/api/v1/llm/presets"},
	{"POST", "/api/v1/llm/models"},
	{"POST", "/api/v1/llm/verify"},
	{"POST", "/api/v1/detect"},
	{"GET", "/api/v1/remote/bundle"},
	{"POST", "/api/v1/connections"},
	{"PATCH", "/api/v1/connections/{name}"},
	{"DELETE", "/api/v1/connections/{name}"},
	{"POST", "/api/v1/connections/{name}/probe"},
	{"GET", "/api/v1/diagnostics"},
	{"GET", "/api/v1/deployed/{item_id}"},
	{"GET", "/api/sessions/{session_id}"},
	{"GET", "/api/sessions/{session_id}/pending"}, {"GET", "/api/sessions/{session_id}/transcript"},
	{"GET", "/api/sessions/{session_id}/tool-output/{index}"},
	{"GET", "/api/sessions/{session_id}/events"},
	{"POST", "/api/selfcheck/start"},
	{"GET", "/api/selfcheck/{job_id}/events"},
	{"GET", "/api/v1/remote/sessions/{bridge_id}/events"},
	{"POST", "/api/sessions"},
	{"POST", "/api/sessions/{session_id}/cancel"},
	{"POST", "/api/sessions/{session_id}/resume"},
	{"POST", "/api/sessions/{session_id}/approve"},
	{"DELETE", "/api/sessions/{session_id}"},
	// ── 第 2 条（前后端分离两仓）：接入组件 + 读组件清单 ──
	{"POST", "/api/sessions/{session_id}/attach"},
	{"GET", "/api/sessions/{session_id}/components"},
	{"GET", "/api/v1/sessions/{session_id}/rollback/preview"},
	{"GET", "/api/v1/sessions/{session_id}/rollback/check"},
	{"POST", "/api/v1/sessions/{session_id}/rollback"},
	{"POST", "/api/selfcheck"},
	{"POST", "/api/ask"},
	{"POST", "/api/v1/deployed/{item_id}/stop-holders"},
	{"POST", "/api/v1/deployed/{item_id}/{action}"},
	{"DELETE", "/api/v1/deployed/{item_id}"},
	{"POST", "/api/v1/storage/data-dir"},
	{"POST", "/api/v1/pick-folder"},
	{"POST", "/api/v1/open-folder"},
	{"GET", "/api/v1/jiuwen/status"},
	{"GET", "/api/v1/jiuwen/runs/{run_id}/status"},
	{"POST", "/api/v1/jiuwen/probe"},
	{"POST", "/api/v1/jiuwen/start"},
	{"GET", "/api/v1/jiuwen/events"},
	{"GET", "/api/v1/jiuwen/runs/{run_id}/events"},
	{"POST", "/api/v1/remote/sessions"},
	{"POST", "/api/v1/remote/sessions/{bridge_id}/approve"},
	{"POST", "/api/v1/remote/sessions/{bridge_id}/stop"},
}

func TestNilHooksDoNotRegisterRoutes(t *testing.T) {
	handler := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test",
		Token:   func() string { return "tok" },
	}).Handler()
	for _, row := range nilHookRoutes {
		path := strings.NewReplacer("{key}", "mysql", "{name}", "box", "{item_id}", "x",
			"{session_id}", "s1", "{index}", "0", "{job_id}", "j1",
			"{bridge_id}", "r1", "{run_id}", "s1",
		).Replace(row.path)
		request := httptest.NewRequest(row.method, path, strings.NewReader("{}"))
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != 404 {
			t.Errorf("%s %s（钩子为 nil）应当 404，实际 %d：%s", row.method, path,
				recorder.Code, recorder.Body.String())
			continue
		}
		if !strings.Contains(recorder.Body.String(), `"detail":"Not Found"`) {
			t.Errorf("%s %s 的 404 必须是 FastAPI 形状：%s", row.method, path,
				recorder.Body.String())
		}
	}
	wiring := httpapi.SystemConnections(connectionsDepsForProbeTest(t, t.TempDir()),
		func(string) string { return "" })
	wired := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test", Token: func() string { return "tok" }, Connections: wiring,
	}).Handler()
	request := httptest.NewRequest("POST", "/api/v1/connections", strings.NewReader("{}"))
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	wired.ServeHTTP(recorder, request)
	if recorder.Code != 400 {
		t.Errorf("接上 Connections 之后 `{}` 应当 400（缺 host），实际 %d：%s",
			recorder.Code, recorder.Body.String())
	}
}

func TestDepsHookFieldsAreNilCheckable(t *testing.T) {
	pureValues := map[string]bool{
		"Version": true, "ProtocolVersion": true, "IndexHTML": true, "PID": true,
	}
	typ := reflect.TypeOf(httpapi.Deps{})
	seen := 0
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if pureValues[field.Name] {
			if field.Type.Kind() != reflect.String && field.Type.Kind() != reflect.Int {
				t.Errorf("%s 应当是纯值字段（string/int），实际 %s", field.Name, field.Type)
			}
			continue
		}
		seen++
		switch field.Type.Kind() {
		case reflect.Func, reflect.Pointer, reflect.Interface, reflect.Map,
			reflect.Slice, reflect.Chan:
		default:
			t.Errorf("Deps.%s 是值类型 %s —— `!= nil` 对它恒真，"+
				"端点会被无条件注册（§10.4 第 69 条）。请改成指针/接口/函数。",
				field.Name, field.Type)
		}
	}
	if seen != 57 {
		t.Errorf("Deps 的钩子字段数是 %d（期望 56）—— 增删钩子时记得同步这个数与"+
			"`nilHookRoutes` 账本", seen)
	}
}

func TestConnectionsInjectionPointCount(t *testing.T) {
	typ := reflect.TypeOf(httpapi.ConnectionsWiring{})
	count := 0
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.Type.Kind() == reflect.Func {
			count++
		}
	}
	if count != 4 {
		t.Errorf("ConnectionsWiring 的函数钩子数是 %d（期望 4：Run / GateEnv / "+
			"ImportPrivateKey / StoreSecret）", count)
	}
	if httpapi.ConnectionsInjectionPointCount() != 5 {
		t.Errorf("ConnectionsInjectionPointCount() 应当与 `Require()` 点名的项数一致（5），实际 %d",
			httpapi.ConnectionsInjectionPointCount())
	}
}

func TestConnectionsWritesLandInTheInjectedRegistry(t *testing.T) {
	home := t.TempDir()
	cxDeps := connectionsDepsForProbeTest(t, home)
	wiring := httpapi.SystemConnections(cxDeps, func(string) string { return "" })
	handler := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test", Token: func() string { return "tok" }, Connections: wiring,
	}).Handler()

	create := httptest.NewRequest("POST", "/api/v1/connections", strings.NewReader(
		`{"name":"box","host":"example.invalid","user":"root"}`))
	create.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, create)
	if recorder.Code != 200 {
		t.Fatalf("登记失败：%d %s", recorder.Code, recorder.Body.String())
	}
	registryPath := filepath.Join(home, "deployfix-home", "remotes.json")
	if _, err := os.Stat(registryPath); err != nil {
		t.Fatalf("登记表应当落在**注入的数据目录**（%s）：%v", registryPath, err)
	}
	remove := httptest.NewRequest("DELETE", "/api/v1/connections/box", strings.NewReader(""))
	remove.Header.Set("X-DeployFix-Token", "tok")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, remove)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), `"connections":[]`) {
		t.Fatalf("删除应当回空登记表：%d %s", recorder.Code, recorder.Body.String())
	}
}

func TestRequestBodiesRejectInvalidJSON(t *testing.T) {
	wiring := httpapi.SystemConnections(connectionsDepsForProbeTest(t, t.TempDir()),
		func(string) string { return "" })
	handler := httpapi.New(httpapi.Deps{
		Version: "0.0.0-test", Token: func() string { return "tok" }, Connections: wiring,
	}).Handler()
	request := httptest.NewRequest("POST", "/api/v1/connections", strings.NewReader("{not json"))
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != 422 {
		t.Fatalf("坏 JSON 应当 422（FastAPI 的 json_invalid 那一族），实际 %d：%s",
			recorder.Code, recorder.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("422 体应当是 JSON：%v", err)
	}
	if _, ok := payload["detail"]; !ok {
		t.Errorf("422 体必须是 FastAPI 的 detail 形状：%s", recorder.Body.String())
	}
	request = httptest.NewRequest("POST", "/api/v1/connections", strings.NewReader(""))
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != 400 || !strings.Contains(recorder.Body.String(), "缺少 host") {
		t.Errorf("空 body 应当 400「缺少 host」，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
}
