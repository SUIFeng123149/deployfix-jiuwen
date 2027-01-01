package web_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/registry"
)

// wiringTranscriptLine 造一条会话记录行（`collectCommandCwds` 在任何嵌套深度上认
// `{argv: [...], cwd: "…"}` 这种形状，所以包一层 `args` 就是生产那种形状）。
func wiringTranscriptLine(argv []string, cwd string) string {
	tokens := make([]string, 0, len(argv))
	for _, token := range argv {
		tokens = append(tokens, fmt.Sprintf("%q", token))
	}
	return fmt.Sprintf(`{"kind":"tool","name":"exec_command","args":{"argv":[%s],"cwd":%q}}`,
		strings.Join(tokens, ","), cwd)
}

func wiringSaveRows(t *testing.T, home string, rows []*registry.Item) {
	t.Helper()
	if err := registry.Deployed.Save(home, rows, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("写登记表失败：%v", err)
	}
}

func wiringCommands(t *testing.T, home string, id string) []string {
	t.Helper()
	rows, err := registry.Deployed.Load(home)
	if err != nil {
		t.Fatalf("读登记表失败：%v", err)
	}
	for _, row := range rows {
		if row.Str("id") != id {
			continue
		}
		out := []string{}
		for _, cmd := range row.StrLists("start_cmds") {
			out = append(out, strings.Join(cmd, " "))
		}
		return out
	}
	t.Fatalf("登记表里找不到 %s", id)
	return nil
}

func TestDeployedStartAbsorbsOnlyItsOwnSessionCommands(t *testing.T) {
	home := t.TempDir()
	mainRoot := filepath.Join(home, "main")
	compRoot := filepath.Join(mainRoot, "front")
	const sid = "swire00001"

	mainRow := registry.NewItem(registry.Deployed)
	mainRow.Set("id", "dwire000001")
	mainRow.Set("name", "wire-main")
	mainRow.Set("form", "local")
	mainRow.Set("root", mainRoot)
	mainRow.Set("session_id", sid)
	mainRow.Set("start_cmd", []any{"java", "-jar", "main.jar"})
	mainRow.Set("start_cmds", []any{[]any{"java", "-jar", "main.jar"}})

	compRow := registry.NewItem(registry.Deployed)
	compRow.Set("id", "dwire000002")
	compRow.Set("name", "wire-front")
	compRow.Set("form", "local")
	compRow.Set("root", compRoot)
	compRow.Set("session_id", sid)
	compRow.Set("start_cmd", []any{"npm", "run", "dev"})
	compRow.Set("start_cmds", []any{[]any{"npm", "run", "dev"}})
	wiringSaveRows(t, home, []*registry.Item{mainRow, compRow})

	dir := filepath.Join(home, "sessions", sid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("造会话目录失败：%v", err)
	}
	lines := []string{
		wiringTranscriptLine([]string{"java", "-jar", "main.jar"}, mainRoot),
		wiringTranscriptLine([]string{"npm", "run", "dev"}, compRoot),
		wiringTranscriptLine([]string{"python", "-m", "http.server"}, filepath.Join(mainRoot, "tools")),
		wiringTranscriptLine([]string{"pnpm", "build"}, filepath.Join(compRoot, "sub")),
	}
	if err := os.WriteFile(filepath.Join(dir, "transcript.jsonl"),
		[]byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("写会话记录失败：%v", err)
	}

	system := buildTestSystemAt(t, home, nil)

	for _, argv := range [][]string{
		{"java", "-jar", "main.jar"},
		{"npm", "run", "dev"},
		{"python", "-m", "http.server"},
		{"pnpm", "build"},
	} {
		items := make([]any, 0, len(argv))
		for _, token := range argv {
			items = append(items, token)
		}
		if err := system.Sessions.AddCommand(sid, items, 1, "auto", nil); err != nil {
			t.Fatalf("写命令失败：%v", err)
		}
	}

	handler := system.Handler()
	start := func(id string) string {
		request := httptest.NewRequest("POST", "/api/v1/deployed/"+id+"/start", nil)
		request.Header.Set("X-DeployFix-Token", "tok")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != 200 {
			t.Fatalf("POST /api/v1/deployed/%s/start 应当 200，实际 %d：%s",
				id, recorder.Code, recorder.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("回包不是 JSON：%v（%s）", err, recorder.Body.String())
		}
		return fmt.Sprintf("%v", payload["message"])
	}
	if message := start("dwire000001"); !strings.Contains(message, "工程目录不在了") {
		t.Fatalf("root 不在时 `localStart` 应当如实说「工程目录不在了」，实际：%s", message)
	}
	if message := start("dwire000002"); !strings.Contains(message, "工程目录不在了") {
		t.Fatalf("root 不在时 `localStart` 应当如实说「工程目录不在了」，实际：%s", message)
	}

	// ⑥ 核写盘结果。
	gotMain := wiringCommands(t, home, "dwire000001")
	wantMain := []string{"java -jar main.jar", "python -m http.server"}
	if strings.Join(gotMain, "|") != strings.Join(wantMain, "|") {
		t.Errorf("主项目那行该吸收的只有「自己 root 下、登记里还没有」的那条（v0.56.46 自愈）"+
			"且**不许**吸组件的（v0.56.97 的 cwd 过滤）：\n  想要 %v\n  实际 %v\n"+
			"（实际等于仅登记值 ⇒ `CommandsFn` 没接上；多出 npm/pnpm ⇒ cwd 过滤没生效）",
			wantMain, gotMain)
	}
	gotComp := wiringCommands(t, home, "dwire000002")
	wantComp := []string{"npm run dev", "pnpm build"}
	if strings.Join(gotComp, "|") != strings.Join(wantComp, "|") {
		t.Errorf("组件那行同理（含嵌套 root 的**最深匹配**：`front/sub` 归组件、不归主项目）：\n"+
			"  想要 %v\n  实际 %v", wantComp, gotComp)
	}
}
