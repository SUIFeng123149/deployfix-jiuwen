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

// 装配守卫（P3 第一块）：这一层最危险的错误不是"端点算错"，而是**端点悄悄挂了**——
// 钩子为 nil 时若"看起来成功"地返回空，客户端拿到的是半成品（§10.4 第 43 条）。
//
// 三件事一起钉：
//  1. 每一个可选钩子为 nil → 端点**不注册** → 404「Not Found」；
//  2. `Deps` 里凡是被 `!= nil` 判过的字段都必须是"可为 nil"的类型
//     （§10.4 第 69 条：值类型装箱进 `any` 之后**永远不等于 nil**）；
//  3. `ConnectionsWiring` 的注入点个数与 `Require()` 的点名一致（反射数一遍）。

// nilHookRoutes 是"只有钩子存在才注册"的全部端点（方法 + 路径）。
//
// **新加端点时这里必须同步** —— 它就是"没接线就不注册"这条规矩的账本。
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
	// ── P3 第一块 ──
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
	// ── P3 第六块 ──
	{"POST", "/api/sessions"},
	{"POST", "/api/sessions/{session_id}/cancel"},
	{"POST", "/api/sessions/{session_id}/resume"},
	{"POST", "/api/sessions/{session_id}/approve"},
	{"DELETE", "/api/sessions/{session_id}"},
	// ── 第 2 条（前后端分离两仓）：接入组件 + 读组件清单 ──
	{"POST", "/api/sessions/{session_id}/attach"},
	{"GET", "/api/sessions/{session_id}/components"},
	// ── 2026-10-23（R1）：会话回滚（`/api/v1` —— 破坏性动作必须带 token）──
	// 预览是 GET（只读、无副作用），执行是 POST；两条共用同一份判据层。
	{"GET", "/api/v1/sessions/{session_id}/rollback/preview"},
	{"GET", "/api/v1/sessions/{session_id}/rollback/check"},
	{"POST", "/api/v1/sessions/{session_id}/rollback"},
	{"POST", "/api/selfcheck"},
	// ── P3 第十一块后半 ──
	{"POST", "/api/ask"},
	// ── P3 第十三块（W4 六条写/动作端点）──
	//
	// ⚠ 三条 `{item_id}` 路由**必须**在这里：`nilHookRoutes` 就是"没接线就不注册"的账本，
	// 而这六条是本轮的主角（「我的项目」的启动/停止/重启/日志/打开目录按钮 + 导出诊断包）。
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
	// ── P3 第十五块（W8 远端编排链三条写路由）──
	//
	// ⚠ 它们与 `GET …/{bridge_id}/events` **共用** `RemoteEvents` 那条"桥存在性"判据：
	// 活流钩子没接上时，三条写路由**也不注册**（不出现"能开桥但看不到事件"的半成品）。
	{"POST", "/api/v1/remote/sessions"},
	{"POST", "/api/v1/remote/sessions/{bridge_id}/approve"},
	{"POST", "/api/v1/remote/sessions/{bridge_id}/stop"},
}

func TestNilHooksDoNotRegisterRoutes(t *testing.T) {
	// 只接 Token / Version（`/api/v1/health` 与协议面是**真值**端点，不靠钩子）。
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
	// 阴性对照：接上 Connections 之后，写接口不再是 404（**判据要能双向开合**）。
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

// TestDepsHookFieldsAreNilCheckable 挡的是 §10.4 第 69 条那个坑：
// 若把某个钩子写成**值类型**（`Connections ConnectionsWiring` 而不是 `*ConnectionsWiring`），
// `!= nil` 恒真 → 端点永远注册 → 钩子没接也会被调用（"看起来成功"的装配缺口）。
//
// 判据：`Deps` 里除四个纯值字段（Version / ProtocolVersion / IndexHTML / PID）之外的
// **每一个**字段都必须是"可为 nil"的类型（func / pointer / interface / map / slice / chan）。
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
			// 可为 nil —— `!= nil` 是有效的判据。
		default:
			t.Errorf("Deps.%s 是值类型 %s —— `!= nil` 对它恒真，"+
				"端点会被无条件注册（§10.4 第 69 条）。请改成指针/接口/函数。",
				field.Name, field.Type)
		}
	}
	// 账本：钩子字段数（23 个旧 + P3 第一块 12 个 + P3 第六块 7 个 + P3 第十一块后半 1 个
	// + P3 第十三块 6 个 + P3 第十五块 3 个 + 第 2 条 2 个 + 第 3 条 3 个 + R1 回滚 2 个 = 59，
	// 去掉 4 个纯值字段 = 55）。少一个说明有人删了钩子没同步这里。
	if seen != 57 {
		t.Errorf("Deps 的钩子字段数是 %d（期望 56）—— 增删钩子时记得同步这个数与"+
			"`nilHookRoutes` 账本", seen)
	}
}

// TestConnectionsInjectionPointCount：`ConnectionsWiring` 的注入点个数要能被反射数出来
// （`Require()` 里逐项点名的那些）。
func TestConnectionsInjectionPointCount(t *testing.T) {
	typ := reflect.TypeOf(httpapi.ConnectionsWiring{})
	count := 0
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.Type.Kind() == reflect.Func {
			count++
		}
	}
	// `Deps` 是**值**字段（它内部 11 个注入点由 connections 自己的装配守卫管），
	// 这里数的是本结构体直接持有的函数钩子。
	if count != 4 {
		t.Errorf("ConnectionsWiring 的函数钩子数是 %d（期望 4：Run / GateEnv / "+
			"ImportPrivateKey / StoreSecret）", count)
	}
	if httpapi.ConnectionsInjectionPointCount() != 5 {
		t.Errorf("ConnectionsInjectionPointCount() 应当与 `Require()` 点名的项数一致（5），实际 %d",
			httpapi.ConnectionsInjectionPointCount())
	}
}

// TestConnectionsWritesLandInTheInjectedRegistry：写操作必须落在**注入的数据目录**上。
//
// 这条守的是"绕开注入点自己去写盘"那一类事故：路由体若自己拼一个 `home`（或忽略
// `Deps.AppDir`），登记表就会落到**用户真实目录**（`~/.deployfix/remotes.json`）——
// 那既是"金标里一次真写盘都不许发生"的违反，也是真机上"测试污染用户环境"的来源。
//
// 判据落在**文件系统的事实**上：`<注入目录>/remotes.json` 必须真的出现。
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
	// 删除留痕：登记表里那个目标真的没了。
	remove := httptest.NewRequest("DELETE", "/api/v1/connections/box", strings.NewReader(""))
	remove.Header.Set("X-DeployFix-Token", "tok")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, remove)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), `"connections":[]`) {
		t.Fatalf("删除应当回空登记表：%d %s", recorder.Code, recorder.Body.String())
	}
}

// TestRequestBodiesRejectInvalidJSON：写接口的请求体解析口径（与 `/api/v1/detect` 同一族）。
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
	// 空 body = `dict(payload or {})` → 走"缺 host"那条 400（**不是** 422）。
	request = httptest.NewRequest("POST", "/api/v1/connections", strings.NewReader(""))
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != 400 || !strings.Contains(recorder.Body.String(), "缺少 host") {
		t.Errorf("空 body 应当 400「缺少 host」，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
}
