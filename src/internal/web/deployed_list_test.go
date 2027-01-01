package web_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/registry"
)

func TestDeployedListReturnsEveryRegisteredRow(t *testing.T) {
	home := t.TempDir()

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
	if len(payload.Deployed) != len(items) {
		t.Fatalf("登记表里 %d 行，`/api/v1/deployed` 只回了 %d 行"+
			"（少一行 = 界面上「我的项目」少一条）：%s",
			len(items), len(payload.Deployed), recorder.Body.String())
	}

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
	if _, ok := byID["dlist0000002"]; !ok {
		t.Errorf("只有 id 的那一行没回（默认值补齐那条路把它吞了）：%s", recorder.Body.String())
	}
}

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
