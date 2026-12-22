package httpapi_test

// W4 六条写/动作端点的**路由体判据**（P3 第十三块）。
//
// 这一层为什么需要自己的判据：`internal/deployed` 的判据层（`Action`/`Get`/`Remove`）
// 与 `internal/folderpick` 的判据都在各自的包里冻着，而**路由体**（状态码 / 文案 / 请求体
// 校验 / **次序**）只有这里能钉 —— 它正是"按钮按不动 / 按了报错形状不对"的那一层。
//
// **每一条期望值都是跑参考实现实测来的**（`_scratch/round_p3_13/refprobe_http.py`，
// 输出 `refprobe.out`），不是照抄读代码的印象。三条最容易搞错的：
//   - `{item_id}/{action}` **先查项目、再认动作** ⇒「项目不存在 + 动作拼错」回 **404**
//     （不是 400）；
//   - `?purge=` 的空串 / 看不懂的值是 **422 `bool_parsing`**（不是"当假值"）；
//   - `pick-folder` / `open-folder` 走 pydantic 模型：**完全没有 body** 是
//     `loc:["body"]` + `input:null`，而"有必填字段的模型 + 空对象"是
//     `loc:["body","location"]` + `input` = 整个 body。
//
// 「判别性」那一端（本文件下半）：拿**假 deps** 走同一格 —— 路由必须把**解析后的实参**
// 一个不差地交给钩子（记下来的入参就是判据），而"该拦在路由里的"必须在**碰钩子之前**拦下
// （空 `targets` / 空 `path` / 坏 `purge` 都不许走到钩子）。一个"看起来成功但不接线"的空壳
// 在这两条下当场露馅。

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

// callW4 打一条请求（默认带 token —— 与其它域同一口径）。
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

	// 数组 body → 422 `dict_type`（pydantic 对 `dict | None` 的形状）。
	status, body = callW4(t, handler, "POST", "/api/v1/deployed/dlocal00001/stop-holders", `[1]`)
	if status != 422 || !strings.Contains(body, `"dict_type"`) ||
		!strings.Contains(body, `"loc":["body"]`) {
		t.Errorf("数组 body → 422 dict_type，实际 %d %s", status, body)
	}
}

// TestW4ActionOrderAndShapes：**次序是契约**（先查项目、再认动作）。
func TestW4ActionOrderAndShapes(t *testing.T) {
	// ① 项目不存在 + 动作拼错 → 404（**不是** 400）—— 实测过的那一条。
	recorder := &w4Recorder{}
	handler := recorder.handler()
	status, body := callW4(t, handler, "POST", "/api/v1/deployed/nope/definitely-not-an-action", ``)
	if status != 404 || body != `{"message":"没有这个项目：nope"}` {
		t.Errorf("项目不存在 → 404（先查项目），实际 %d %s", status, body)
	}

	// ② 项目在 + 动作不认识 → 400。
	recorder = &w4Recorder{actionFound: true}
	handler = recorder.handler()
	status, body = callW4(t, handler, "POST",
		"/api/v1/deployed/dlocal00001/definitely-not-an-action", ``)
	if status != 400 || body != `{"message":"不认识的动作：definitely-not-an-action"}` {
		t.Errorf("动作不认识 → 400，实际 %d %s", status, body)
	}

	// ③ 项目在 + 动作认识 → 200 + 载荷。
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
	// 动作端点**不读请求体**（参考实现也没有 body 参数）：带一个坏 body 也照样走。
	status, _ = callW4(t, handler, "POST", "/api/v1/deployed/dlocal00001/status", `[1,2]`)
	if status != 200 {
		t.Errorf("动作端点不该读请求体，实际 %d", status)
	}
}

// TestW4DeletePurgeQuery：`?purge=` 的 pydantic bool 解析（**空串是 422**，实测）。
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
	// 空串 / 看不懂的值 → **422 bool_parsing**（不是"当假值"）。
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
	// 非 purge：找不到也是 200 `{"ok":false}`（参考实现实测）。
	recorder := &w4Recorder{}
	status, body := callW4(t, recorder.handler(), "DELETE", "/api/v1/deployed/nope", ``)
	if status != 200 || body != `{"ok":false}` {
		t.Errorf("非 purge 找不到 → 200 {\"ok\":false}，实际 %d %s", status, body)
	}
	// purge：找不到 → 404。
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
	// `{"path": 5}` → `str(5)` = "5"（实测：参考实现真的把数据目录指向了 "5"）。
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
	// 载荷 `ok=false` → 400 + 载荷里的 message（没有 message → 「设置失败」）。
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
	// 数组 body → 422 `dict_type`。
	status, body = callW4(t, handler, "POST", "/api/v1/storage/data-dir", `[1]`)
	if status != 422 || !strings.Contains(body, `"dict_type"`) {
		t.Errorf("数组 body → 422 dict_type，实际 %d %s", status, body)
	}
}

// TestW4PickFolder：pydantic 模型的三档请求体 + 远程拒绝（**越远程越不能弹**）。
func TestW4PickFolder(t *testing.T) {
	recorder := &w4Recorder{pickPayload: pyjson.NewObjectFrom(
		pyjson.F("ok", true), pyjson.F("path", "/opt/chosen"))}
	handler := recorder.handler()

	// ① 完全没有 body → 422 `missing` + `loc:["body"]` + `input:null`（实测）。
	status, body := callW4(t, handler, "POST", "/api/v1/pick-folder", ``)
	if status != 422 || !strings.Contains(body, `"loc":["body"]`) ||
		!strings.Contains(body, `"type":"missing"`) {
		t.Errorf("空 body → 422 missing（loc 只有 body），实际 %d %s", status, body)
	}
	// ② 非对象 → 422 `model_attributes_type`（实测 `[1,2]`）。
	status, body = callW4(t, handler, "POST", "/api/v1/pick-folder", `[1,2]`)
	if status != 422 || !strings.Contains(body, `"model_attributes_type"`) {
		t.Errorf("数组 body → 422 model_attributes_type，实际 %d %s", status, body)
	}
	// ③ 空对象合法（两个字段都有默认值）→ 走钩子。
	status, body = callW4(t, handler, "POST", "/api/v1/pick-folder", `{}`)
	if status != 200 || body != `{"ok":true,"path":"/opt/chosen"}` {
		t.Errorf("空对象 → 200 + 钩子载荷，实际 %d %s", status, body)
	}
	if len(recorder.picks) != 1 || recorder.picks[0] != "" {
		t.Errorf("initial 缺省应当是空串（判别性）：%v", recorder.picks)
	}
	// ④ `remote: true` → 如实拒绝（**纯文案，不进钩子**）+ 保序体。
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
	// ⑤ `initial` 类型不对 → 422 `string_type`。
	status, body = callW4(t, handler, "POST", "/api/v1/pick-folder", `{"initial":5}`)
	if status != 422 || !strings.Contains(body, `"string_type"`) {
		t.Errorf("initial 类型不对 → 422 string_type，实际 %d %s", status, body)
	}
	// ⑥ `remote` 看不懂 → 422 `bool_parsing`。
	status, body = callW4(t, handler, "POST", "/api/v1/pick-folder", `{"remote":"maybe"}`)
	if status != 422 || !strings.Contains(body, `"bool_parsing"`) {
		t.Errorf("remote 看不懂 → 422 bool_parsing，实际 %d %s", status, body)
	}
}

// TestW4OpenFolder：`DetectBody.location` 必填（缺 → 422；null → 422 string_type）。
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

// TestW4HooksAreOptional：钩子为 nil → 那一条**不注册**（404「Not Found」，不是 500）。
//
// 这是"没接线就 404"这条规矩在这一族上的判据（账本在 `wiring_test.go` 的 `nilHookRoutes`，
// 这里再钉一次"少了哪一条是**哪一个**钩子决定的"）。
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
