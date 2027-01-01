package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
)

// w4Recorder 是这一组判据用的假 deps：记下每一次调用与实参。
type w4Recorder struct {
	stopHolders []string
	actions     []string
	removes     []string
	dataDir     []string
	picks       []string
	opens       []string

	stopHoldersFound bool
	actionFound      bool
	actionPayload    any
	removeFound      bool
	dataDirPayload   any
	dataDirErr       error
	pickPayload      any
	openPayload      any
}

func (r *w4Recorder) handler() http.Handler {
	return httpapi.New(httpapi.Deps{
		Version: "0.0.0-test",
		Token:   func() string { return "tok" },
		DeployedStopHolders: func(itemID string, targets []any) (any, bool) {
			r.stopHolders = append(r.stopHolders, itemID+":"+pyjson.CanonicalString(targets))
			if !r.stopHoldersFound {
				return nil, false
			}
			return map[string]any{"ok": true, "killed": []any{}, "skipped": []any{}}, true
		},
		DeployedAction: func(itemID string, action string) (any, bool) {
			r.actions = append(r.actions, itemID+":"+action)
			if !r.actionFound {
				return nil, false
			}
			if r.actionPayload != nil {
				return r.actionPayload, true
			}
			return nil, true // 项目在、动作不认识
		},
		DeployedRemove: func(itemID string, purge bool) (any, bool) {
			r.removes = append(r.removes, itemID+":"+boolText(purge))
			if !r.removeFound {
				return nil, false
			}
			return map[string]any{"ok": true}, true
		},
		StorageDataSetDir: func(target string, migrate bool, move bool,
			dryRun bool) (any, error) {
			r.dataDir = append(r.dataDir, target+":"+boolText(migrate)+":"+boolText(move)+
				":"+boolText(dryRun))
			if r.dataDirErr != nil {
				return nil, r.dataDirErr
			}
			return r.dataDirPayload, nil
		},
		PickFolder: func(initial string) (any, error) {
			r.picks = append(r.picks, initial)
			return r.pickPayload, nil
		},
		OpenFolder: func(location string) (any, error) {
			r.opens = append(r.opens, location)
			return r.openPayload, nil
		},
	}).Handler()
}

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func callW4(t *testing.T, handler http.Handler, method, path, body string) (int, string) {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

// TestW4StopHoldersShapes：`POST /api/v1/deployed/{item_id}/stop-holders`。
func TestW4StopHoldersShapes(t *testing.T) {
	recorder := &w4Recorder{}
	handler := recorder.handler()

	status, body := callW4(t, handler, "POST", "/api/v1/deployed/nope/stop-holders",
		`{"targets":[{"pid":1}]}`)
	if status != 404 || body != `{"message":"没有这个项目：nope"}` {
		t.Errorf("项目不存在 → 404 + message 形状，实际 %d %s", status, body)
	}

	recorder = &w4Recorder{stopHoldersFound: true}
	handler = recorder.handler()
	for _, testCase := range []struct{ name, body string }{
		{"空对象", `{}`},
		{"空 body", ``},
		{"targets 为 null", `{"targets":null}`},
		{"targets 为 []", `{"targets":[]}`},
	} {
		status, body = callW4(t, handler, "POST",
			"/api/v1/deployed/dlocal00001/stop-holders", testCase.body)
		if status != 400 || !strings.Contains(body, "没给要结束的进程（targets 为空）") {
			t.Errorf("%s → 400「targets 为空」，实际 %d %s", testCase.name, status, body)
		}
	}
	if len(recorder.stopHolders) != 0 {
		t.Errorf("空 targets 必须在**碰钩子之前**拦下（判别性），实际调了 %v", recorder.stopHolders)
	}

	status, body = callW4(t, handler, "POST", "/api/v1/deployed/dlocal00001/stop-holders",
		`{"targets":[{"pid":7,"cmdline":"x"}]}`)
	if status != 200 || !strings.Contains(body, `"ok":true`) {
		t.Errorf("有 targets → 200 + 钩子的载荷，实际 %d %s", status, body)
	}
	if len(recorder.stopHolders) != 1 ||
		recorder.stopHolders[0] != `dlocal00001:[{"cmdline":"x","pid":7}]` {
		t.Errorf("交给钩子的实参不对（判别性）：%v", recorder.stopHolders)
	}

	status, body = callW4(t, handler, "POST", "/api/v1/deployed/dlocal00001/stop-holders", `[1]`)
	if status != 422 || !strings.Contains(body, `"dict_type"`) ||
		!strings.Contains(body, `"loc":["body"]`) {
		t.Errorf("数组 body → 422 dict_type，实际 %d %s", status, body)
	}
}

func TestW4ActionOrderAndShapes(t *testing.T) {
	recorder := &w4Recorder{}
	handler := recorder.handler()
	status, body := callW4(t, handler, "POST", "/api/v1/deployed/nope/definitely-not-an-action", ``)
	if status != 404 || body != `{"message":"没有这个项目：nope"}` {
		t.Errorf("项目不存在 → 404（先查项目），实际 %d %s", status, body)
	}

	recorder = &w4Recorder{actionFound: true}
	handler = recorder.handler()
	status, body = callW4(t, handler, "POST",
		"/api/v1/deployed/dlocal00001/definitely-not-an-action", ``)
	if status != 400 || body != `{"message":"不认识的动作：definitely-not-an-action"}` {
		t.Errorf("动作不认识 → 400，实际 %d %s", status, body)
	}

	recorder = &w4Recorder{actionFound: true,
		actionPayload: map[string]any{"state": "unknown", "detail": "本地形态且没记端口：请用启动脚本自己确认"}}
	handler = recorder.handler()
	status, body = callW4(t, handler, "POST", "/api/v1/deployed/dlocal00001/status", ``)
	if status != 200 || !strings.Contains(body, `"state":"unknown"`) {
		t.Errorf("动作认识 → 200 + 载荷，实际 %d %s", status, body)
	}
	if len(recorder.actions) != 1 || recorder.actions[0] != "dlocal00001:status" {
		t.Errorf("交给钩子的实参不对（判别性）：%v", recorder.actions)
	}
	status, _ = callW4(t, handler, "POST", "/api/v1/deployed/dlocal00001/status", `[1,2]`)
	if status != 200 {
		t.Errorf("动作端点不该读请求体，实际 %d", status)
	}
}

func TestW4DeletePurgeQuery(t *testing.T) {
	for _, row := range []struct {
		query  string
		status int
		purge  bool
	}{
		{"", 200, false}, {"?purge=1", 200, true}, {"?purge=true", 200, true},
		{"?purge=yes", 200, true}, {"?purge=on", 200, true},
		{"?purge=0", 200, false}, {"?purge=false", 200, false},
	} {
		recorder := &w4Recorder{removeFound: true}
		status, body := callW4(t, recorder.handler(), "DELETE",
			"/api/v1/deployed/dlocal00001"+row.query, ``)
		if status != row.status {
			t.Errorf("%s → %d，实际 %d（%s）", row.query, row.status, status, body)
			continue
		}
		if len(recorder.removes) != 1 ||
			recorder.removes[0] != "dlocal00001:"+boolText(row.purge) {
			t.Errorf("%s 交给钩子的 purge 不对（判别性）：%v", row.query, recorder.removes)
		}
	}
	for _, query := range []string{"?purge=", "?purge=maybe"} {
		recorder := &w4Recorder{removeFound: true}
		status, body := callW4(t, recorder.handler(), "DELETE",
			"/api/v1/deployed/dlocal00001"+query, ``)
		if status != 422 || !strings.Contains(body, `"bool_parsing"`) ||
			!strings.Contains(body, `"loc":["query","purge"]`) {
			t.Errorf("%s → 422 bool_parsing，实际 %d %s", query, status, body)
		}
		if len(recorder.removes) != 0 {
			t.Errorf("%s 必须在**碰钩子之前**拦下（判别性）：%v", query, recorder.removes)
		}
	}
	recorder := &w4Recorder{}
	status, body := callW4(t, recorder.handler(), "DELETE", "/api/v1/deployed/nope", ``)
	if status != 200 || body != `{"ok":false}` {
		t.Errorf("非 purge 找不到 → 200 {\"ok\":false}，实际 %d %s", status, body)
	}
	status, body = callW4(t, recorder.handler(), "DELETE", "/api/v1/deployed/nope?purge=1", ``)
	if status != 404 || body != `{"message":"没有这个项目：nope"}` {
		t.Errorf("purge 找不到 → 404，实际 %d %s", status, body)
	}
}

// TestW4StorageDataDir：`str(payload.get("path") or "").strip()` 那一手 + `ok` 决定状态码。
func TestW4StorageDataDir(t *testing.T) {
	recorder := &w4Recorder{dataDirPayload: map[string]any{"ok": true, "target": "/opt/data"}}
	handler := recorder.handler()
	for _, row := range []struct{ name, body string }{
		{"空对象", `{}`}, {"空 body", ``}, {"null path", `{"path":null}`},
		{"空白 path", `{"path":"   "}`}, {"0 path", `{"path":0}`},
	} {
		status, body := callW4(t, handler, "POST", "/api/v1/storage/data-dir", row.body)
		if status != 400 || body != `{"message":"没给目标目录"}` {
			t.Errorf("%s → 400「没给目标目录」，实际 %d %s", row.name, status, body)
		}
	}
	if len(recorder.dataDir) != 0 {
		t.Errorf("空 target 必须在**碰钩子之前**拦下（判别性）：%v", recorder.dataDir)
	}
	status, _ := callW4(t, handler, "POST", "/api/v1/storage/data-dir", `{"path":5}`)
	if status != 200 || recorder.dataDir[0] != "5:false:true:false" {
		t.Errorf(`{"path":5} 应当折成 "5"，实际 %v（status=%d）`, recorder.dataDir, status)
	}
	// `move` 键缺席才是默认真（`payload.get("move", True)`）。
	callW4(t, handler, "POST", "/api/v1/storage/data-dir",
		`{"path":"/x","migrate":true,"move":false,"dry_run":"1"}`)
	if recorder.dataDir[1] != "/x:true:false:true" {
		t.Errorf("migrate/move/dry_run 的解析不对（判别性）：%v", recorder.dataDir[1])
	}
	recorder = &w4Recorder{dataDirPayload: map[string]any{"ok": false,
		"message": "目标目录非空（怕覆盖你的东西）：/x"}}
	status, body := callW4(t, recorder.handler(), "POST", "/api/v1/storage/data-dir", `{"path":"/x"}`)
	if status != 400 || !strings.Contains(body, "目标目录非空") {
		t.Errorf("载荷 ok=false → 400 + 原样 message，实际 %d %s", status, body)
	}
	recorder = &w4Recorder{dataDirPayload: map[string]any{"ok": false}}
	status, body = callW4(t, recorder.handler(), "POST", "/api/v1/storage/data-dir", `{"path":"/x"}`)
	if status != 400 || body != `{"message":"设置失败"}` {
		t.Errorf("载荷 ok=false 且没 message → 400「设置失败」，实际 %d %s", status, body)
	}
	status, body = callW4(t, handler, "POST", "/api/v1/storage/data-dir", `[1]`)
	if status != 422 || !strings.Contains(body, `"dict_type"`) {
		t.Errorf("数组 body → 422 dict_type，实际 %d %s", status, body)
	}
}

func TestW4PickFolder(t *testing.T) {
	recorder := &w4Recorder{pickPayload: pyjson.NewObjectFrom(
		pyjson.F("ok", true), pyjson.F("path", "/opt/chosen"))}
	handler := recorder.handler()

	status, body := callW4(t, handler, "POST", "/api/v1/pick-folder", ``)
	if status != 422 || !strings.Contains(body, `"loc":["body"]`) ||
		!strings.Contains(body, `"type":"missing"`) {
		t.Errorf("空 body → 422 missing（loc 只有 body），实际 %d %s", status, body)
	}
	status, body = callW4(t, handler, "POST", "/api/v1/pick-folder", `[1,2]`)
	if status != 422 || !strings.Contains(body, `"model_attributes_type"`) {
		t.Errorf("数组 body → 422 model_attributes_type，实际 %d %s", status, body)
	}
	status, body = callW4(t, handler, "POST", "/api/v1/pick-folder", `{}`)
	if status != 200 || body != `{"ok":true,"path":"/opt/chosen"}` {
		t.Errorf("空对象 → 200 + 钩子载荷，实际 %d %s", status, body)
	}
	if len(recorder.picks) != 1 || recorder.picks[0] != "" {
		t.Errorf("initial 缺省应当是空串（判别性）：%v", recorder.picks)
	}
	status, body = callW4(t, handler, "POST", "/api/v1/pick-folder",
		`{"remote":true,"initial":"D:/x"}`)
	wantRefusal := `{"ok":false,"supported":false,"message":"这是远程目标：部署目录在对方机器上，` +
		`本机弹不出目录选择器 —— 请直接填对方机器上的路径（例如 /opt/apps/demo）"}`
	if status != 200 || body != wantRefusal {
		t.Errorf("远程目标 → 200 + 原样拒绝文案，实际 %d %s", status, body)
	}
	if len(recorder.picks) != 1 {
		t.Errorf("远程目标**一步都不该碰选择器**（判别性）：%v", recorder.picks)
	}
	status, body = callW4(t, handler, "POST", "/api/v1/pick-folder", `{"initial":5}`)
	if status != 422 || !strings.Contains(body, `"string_type"`) {
		t.Errorf("initial 类型不对 → 422 string_type，实际 %d %s", status, body)
	}
	status, body = callW4(t, handler, "POST", "/api/v1/pick-folder", `{"remote":"maybe"}`)
	if status != 422 || !strings.Contains(body, `"bool_parsing"`) {
		t.Errorf("remote 看不懂 → 422 bool_parsing，实际 %d %s", status, body)
	}
}

func TestW4OpenFolder(t *testing.T) {
	recorder := &w4Recorder{openPayload: map[string]any{"ok": false,
		"message": "目录不存在：/x（可能已被删除或移动）"}}
	handler := recorder.handler()

	status, body := callW4(t, handler, "POST", "/api/v1/open-folder", `{}`)
	if status != 422 || !strings.Contains(body, `"loc":["body","location"]`) ||
		!strings.Contains(body, `"input":{}`) {
		t.Errorf("空对象 → 422 missing 且 input 是**整个 body**，实际 %d %s", status, body)
	}
	if len(recorder.opens) != 0 {
		t.Errorf("缺 location 必须在碰钩子之前拦下（判别性）：%v", recorder.opens)
	}
	status, body = callW4(t, handler, "POST", "/api/v1/open-folder", `{"location":null}`)
	if status != 422 || !strings.Contains(body, `"string_type"`) {
		t.Errorf("location 为 null → 422 string_type，实际 %d %s", status, body)
	}
	status, body = callW4(t, handler, "POST", "/api/v1/open-folder", `{"location":"/x"}`)
	if status != 200 || !strings.Contains(body, "目录不存在") {
		t.Errorf("成功路 → 200 + 钩子载荷，实际 %d %s", status, body)
	}
	if len(recorder.opens) != 1 || recorder.opens[0] != "/x" {
		t.Errorf("交给钩子的 location 不对（判别性）：%v", recorder.opens)
	}
}

func TestW4HooksAreOptional(t *testing.T) {
	handler := httpapi.New(httpapi.Deps{Version: "0.0.0-test",
		Token: func() string { return "tok" }}).Handler()
	for _, row := range []struct{ method, path, body string }{
		{"POST", "/api/v1/deployed/nope/stop-holders", `{"targets":[1]}`},
		{"POST", "/api/v1/deployed/nope/status", ``},
		{"DELETE", "/api/v1/deployed/nope", ``},
		{"POST", "/api/v1/storage/data-dir", `{"path":"/x"}`},
		{"POST", "/api/v1/pick-folder", `{}`},
		{"POST", "/api/v1/open-folder", `{"location":"/x"}`},
	} {
		status, body := callW4(t, handler, row.method, row.path, row.body)
		if status != 404 || !strings.Contains(body, `"detail":"Not Found"`) {
			t.Errorf("%s %s（钩子为 nil）应当 404 FastAPI 形状，实际 %d %s",
				row.method, row.path, status, body)
		}
	}
}
