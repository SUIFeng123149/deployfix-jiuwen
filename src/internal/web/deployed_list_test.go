package web_test

// 这一条是**当时缺失的那个判据**（用户 2026-09-24 报「部署完成项目没出现在我的项目页面中」）。
//
// 缺口形状：`internal/web` 把 `deployed.Env.ListWithStatus()` 的行转成
// `[]map[string]any` 时写成 `if item, ok := row.(map[string]any); ok { … }`，
// 而 `ListWithStatus()` 给的是**保序对象** `*pyjson.Object` ⇒ **每一行都断言失败、每一行都被丢掉**，
// 函数照样回 `(空表, nil)` ⇒ `/api/v1/deployed` 永远 `{"deployed":[]}`。
//
// 为什么单测与金标都没抓住：
//   - `internal/httpapi` 的金标假件直接给 `ListDeployed: func() … []map[string]any{}` ——
//     形状"对"但是**空表**，永远走不到这个适配层；
//   - `internal/deployed` 的金标只验"这一层算出来的行对不对"（那里是 `[]any` + 保序对象，本来就对）；
//   - `acceptance/65` 验的是 `registry` 能读 Python 写的表 —— 也一样到不了 web 适配层。
//   ⇒ 只有**真装配（`web.Build`）+ 真登记表（磁盘上的 `deployed.json`）+ 真 handler**
//   这条链才现形。所以判据就打在这里，而且**按行数对账**（少一行就红）。

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/registry"
)

// TestDeployedListReturnsEveryRegisteredRow：登记表里有几行，`GET /api/v1/deployed` 就必须回几行，
// 且每行的关键格与状态/端口冲突一格不少（界面「我的项目」就是照这几格渲染的）。
func TestDeployedListReturnsEveryRegisteredRow(t *testing.T) {
	home := t.TempDir()

	// 用**生产写面**造两行（不手写 JSON：手写的话文件格式一变，判据就与现实脱钩）。
	// ① 一行"完整"的本地形态；② 一行只有 id 的最小行（走默认值补齐那条路）。
	root := filepath.Join(home, "demo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("造工程目录失败：%v", err)
	}
	full := registry.NewItem(registry.Deployed)
	full.Set("id", "dlist0000001")
	full.Set("name", "demo-local")
	full.Set("form", "local")
	full.Set("root", root)
	full.Set("port", 18080)
	full.Set("ports", []any{18080})
	full.Set("url", "http://localhost:18080")
	full.Set("deployed_at", "2026-01-01T00:00:00Z")
	full.Set("last_result", "ok")
	minimal := registry.NewItem(registry.Deployed)
	minimal.Set("id", "dlist0000002")

	items := []*registry.Item{full, minimal}
	if err := registry.Deployed.Save(home, items, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("写登记表失败：%v", err)
	}

	system := buildTestSystemAt(t, home, nil)
	handler := system.Handler()
	request := httptest.NewRequest("GET", "/api/v1/deployed", nil)
	request.Header.Set("X-DeployFix-Token", "tok")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != 200 {
		t.Fatalf("GET /api/v1/deployed 应当 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}

	var payload struct {
		Deployed []map[string]any `json:"deployed"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("回包不是 JSON：%v（%s）", err, recorder.Body.String())
	}
	// ① **行数对账**：这一条就是"静默丢行"的照妖镜。
	if len(payload.Deployed) != len(items) {
		t.Fatalf("登记表里 %d 行，`/api/v1/deployed` 只回了 %d 行"+
			"（少一行 = 界面上「我的项目」少一条）：%s",
			len(items), len(payload.Deployed), recorder.Body.String())
	}

	// ② 逐格对（界面渲染要用的那几格 + 适配层负责补上的两格）。
	byID := map[string]map[string]any{}
	for _, row := range payload.Deployed {
		id, _ := row["id"].(string)
		byID[id] = row
	}
	got, ok := byID["dlist0000001"]
	if !ok {
		t.Fatalf("第一行没回：%s", recorder.Body.String())
	}
	for key, want := range map[string]string{
		"name": "demo-local", "form": "local", "root": root,
		"url": "http://localhost:18080", "last_result": "ok",
	} {
		if value, _ := got[key].(string); value != want {
			t.Errorf("第一行 %s 应为 %q，实际 %q", key, want, value)
		}
	}
	if port, _ := got["port"].(float64); port != 18080 {
		t.Errorf("第一行 port 应为 18080，实际 %v", got["port"])
	}
	// `ListWithStatus` 补的两格：界面靠 `status` 画状态点、靠 `conflicts` 画端口冲突红字。
	if _, ok := got["status"].(map[string]any); !ok {
		t.Errorf("第一行缺 status 一格（界面状态点就没了）：%v", got["status"])
	}
	if _, ok := got["conflicts"].([]any); !ok {
		t.Errorf("第一行缺 conflicts 一格（界面端口冲突红字就没了）：%v", got["conflicts"])
	}
	// ③ 最小那一行也要在（默认值补齐那条路不许把它吞掉）。
	if _, ok := byID["dlist0000002"]; !ok {
		t.Errorf("只有 id 的那一行没回（默认值补齐那条路把它吞了）：%s", recorder.Body.String())
	}
}

// TestDeployedDetailAndListAgreeOnTheSameFile：**同一份登记表**上，详情面（按 id）与
// 列表面必须都能找到同一行 —— 两者曾经分叉：详情 200、列表空表（用户看到"我的项目是空的"，
// 可 `GET /api/v1/deployed/{id}` 却拿得到）。
func TestDeployedDetailAndListAgreeOnTheSameFile(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "demo2")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("造工程目录失败：%v", err)
	}
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "dagree00001")
	item.Set("name", "agree")
	item.Set("root", root)
	if err := registry.Deployed.Save(home, []*registry.Item{item}, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("写登记表失败：%v", err)
	}

	handler := buildTestSystemAt(t, home, nil).Handler()
	call := func(path string) (int, string) {
		request := httptest.NewRequest("GET", path, nil)
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder.Code, recorder.Body.String()
	}

	detailStatus, detailBody := call("/api/v1/deployed/dagree00001")
	if detailStatus != 200 {
		t.Fatalf("详情面应当 200（这一条本来就通），实际 %d：%s", detailStatus, detailBody)
	}
	listStatus, listBody := call("/api/v1/deployed")
	if listStatus != 200 {
		t.Fatalf("列表面应当 200，实际 %d：%s", listStatus, listBody)
	}
	if !strings.Contains(listBody, `"dagree00001"`) {
		t.Fatalf("详情面拿得到、列表面拿不到 = 两个面读的不是同一份登记表：%s", listBody)
	}
}
