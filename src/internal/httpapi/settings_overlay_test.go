package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/settings"
)

// overlayBackend 起一个把 `internal/settings` 真实现接到 HTTP 面上的后端。
func overlayBackend(t *testing.T) (http.Handler, string) {
	t.Helper()
	home := t.TempDir()
	configPath := filepath.Join(home, "config.toml")
	config := map[string]any{}
	deps := settings.Deps{
		LoadConfig: func() map[string]any { return config },
		Defaults:   map[string]any{},
		ConfigPath: func() string { return configPath },
	}
	deps.WriteValues = func(scalars []settings.Scalar, providers []any) ([]string, error) {
		// 真的走 `internal/config` 的写链太绕（那要真装一份 `config.toml` 的结构），
		// 这里只把"要写什么"落成文本，判据仍然是"最终文件里有 `[client] close_action`"。
		lines := []string{}
		if raw, err := os.ReadFile(configPath); err == nil {
			lines = strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		}
		section := ""
		changed := []string{}
		for _, scalar := range scalars {
			if section != scalar.Section {
				section = scalar.Section
				lines = append(lines, "["+section+"]")
			}
			lines = append(lines, scalar.Key+" = "+pyQuote(scalar.Value))
			changed = append(changed, scalar.Section+"."+scalar.Key)
			// 回填内存态，读回时才看得到新值（真实现里是重新解析文件）。
			if node, ok := config[scalar.Section].(map[string]any); ok {
				node[scalar.Key] = scalar.Value
			} else {
				config[scalar.Section] = map[string]any{scalar.Key: scalar.Value}
			}
		}
		if err := os.WriteFile(configPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			return nil, err
		}
		return changed, nil
	}
	handler := httpapi.New(httpapi.Deps{
		Version:          "0.0.0-test",
		Token:            func() string { return "tok" },
		SettingsSnapshot: func() (map[string]any, error) { return settings.Snapshot(deps), nil },
		SettingsApply:    func(items any) (map[string]any, error) { return settings.Apply(items, deps) },
	}).Handler()
	return handler, configPath
}

// pyQuote 把标量写成 TOML 值（只处理这一条用例会用到的类型）。
func pyQuote(value any) string {
	if text, ok := value.(string); ok {
		return `"` + text + `"`
	}
	return "0"
}

func callSettings(t *testing.T, handler http.Handler, method, body string) (int, string) {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, "/api/v1/settings", reader)
	request.Header.Set("X-DeployFix-Token", "tok")
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code, recorder.Body.String()
}

func TestSettingsOverlayItemIsVisibleAndWritable(t *testing.T) {
	handler, configPath := overlayBackend(t)

	status, body := callSettings(t, handler, "GET", "")
	if status != 200 {
		t.Fatalf("GET /api/v1/settings 状态码 %d：%s", status, body)
	}
	for _, want := range []string{"client.close_action", `"tray"`, `"exit"`,
		"客户端窗口", "关窗时", "需重启引擎/客户端"} {
		if !strings.Contains(body, want) {
			t.Errorf("设置清单里缺少 %q（默认值 / 可选值 / 标签 / 生效范围之一）", want)
		}
	}

	status, body = callSettings(t, handler, "PATCH",
		`{"items":[{"path":"client.close_action","value":"exit"}]}`)
	if status != 200 {
		t.Fatalf("PATCH 状态码 %d：%s", status, body)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("读回 config.toml 失败：%v", err)
	}
	if text := string(raw); !strings.Contains(text, "[client]") ||
		!strings.Contains(text, `close_action = "exit"`) {
		t.Fatalf("改完没有落成 `[client] close_action`：\n%s", text)
	}

	// 读回：值与来源都要跟着变（`source=user` 才是"已改"）。
	_, body = callSettings(t, handler, "GET", "")
	var spec struct {
		Groups []struct {
			Key   string `json:"key"`
			Items []struct {
				Path   string `json:"path"`
				Value  any    `json:"value"`
				Source string `json:"source"`
			} `json:"items"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(body), &spec); err != nil {
		t.Fatalf("解析设置清单失败：%v", err)
	}
	found := false
	for _, group := range spec.Groups {
		if group.Key != "client" {
			continue
		}
		for _, item := range group.Items {
			if item.Path != "client.close_action" {
				continue
			}
			found = true
			if item.Value != "exit" {
				t.Errorf("读回 value = %v，期望 exit", item.Value)
			}
			if item.Source != "user" {
				t.Errorf("读回 source = %q，期望 user", item.Source)
			}
		}
	}
	if !found {
		t.Error("写完之后清单里找不到 `client` 组 / `client.close_action`")
	}
}

func TestSettingsOverlayRejectsAnUnknownValue(t *testing.T) {
	handler, configPath := overlayBackend(t)
	status, body := callSettings(t, handler, "PATCH",
		`{"items":[{"path":"client.close_action","value":"minimize"}]}`)
	if status == 200 {
		t.Fatalf("认不出的值被接受了：%s", body)
	}
	if !strings.Contains(body, "关窗时") {
		t.Errorf("报错要带上标签（页面直接展示）：%s", body)
	}
	if raw, err := os.ReadFile(configPath); err == nil && strings.Contains(string(raw), "minimize") {
		t.Errorf("认不出的值被写进了配置：\n%s", string(raw))
	}
}
