package deployed

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

// sessionBackendArgv / sessionFrontendArgv 就是现场那两条命令，一个字节不改。
func sessionBackendArgv() []string  { return []string{"java", "-jar", "app.jar"} }
func sessionFrontendArgv() []string { return []string{"npm", "run", "dev"} }

func sessionRow(id string, root string, sid string) *registry.Item {
	item := registry.NewItem(registry.Deployed)
	item.Set("id", id)
	item.Set("name", filepath.Base(root))
	item.Set("form", "local")
	item.Set("root", root)
	item.Set("session_id", sid)
	return item
}

// sessionDispatchCase 造"两行共享一个 session"的形状：真 `deployed.json` + 会话里那两条还开着的命令
// + 每条命令真跑过的 cwd。返回夹具与那两行。
func sessionDispatchCase(t *testing.T, backend string, frontend string, sid string) (*middlewareCase, *registry.Item, *registry.Item) {
	t.Helper()
	c := newMiddlewareCase(t, "", nil)
	mainRow := sessionRow("dmain000001", backend, sid)
	compRow := sessionRow("dcomp000001", frontend, sid)
	if err := registry.Deployed.Save(c.env.Deps.Home, []*registry.Item{mainRow, compRow}, "2026-10-15T00:00:00Z"); err != nil {
		t.Fatalf("预置 deployed.json 失败：%v", err)
	}
	c.env.CommandsFn = func(string) ([]map[string]any, error) {
		return []map[string]any{
			{"argv": sessionBackendArgv()},
			{"argv": sessionFrontendArgv()},
		}, nil
	}
	c.env.Deps.CommandCwds = func(string) map[string]string {
		return map[string]string{
			CommandCwdKey(sessionBackendArgv()):  backend,
			CommandCwdKey(sessionFrontendArgv()): frontend,
		}
	}
	return c, mainRow, compRow
}

// sessionCommandsText 把命令列表折成 `["java -jar app.jar"]` 那种可读形状（断言失败时看得懂）。
func sessionCommandsText(cmds [][]string) []string {
	out := []string{}
	for _, cmd := range cmds {
		out = append(out, strings.Join(cmd, " "))
	}
	return out
}

func assertCommands(t *testing.T, what string, got [][]string, want ...string) {
	t.Helper()
	text := sessionCommandsText(got)
	if len(text) != len(want) {
		t.Errorf("%s：期望 %v，实际 %v", what, want, text)
		return
	}
	for index := range want {
		if text[index] != want[index] {
			t.Errorf("%s：期望 %v，实际 %v", what, want, text)
			return
		}
	}
}

func TestSessionCommandsForKeepsOnlyOwnComponentCommands(t *testing.T) {
	backend := t.TempDir()
	frontend := t.TempDir()
	c, mainRow, compRow := sessionDispatchCase(t, backend, frontend, "sdispatch01")

	assertCommands(t, "组件行只该吸收自己的命令", c.env.sessionCommandsFor(compRow), "npm run dev")
	assertCommands(t, "主根行只该吸收自己的命令", c.env.sessionCommandsFor(mainRow), "java -jar app.jar")
}

func TestSessionCommandsForDeepestRootWins(t *testing.T) {
	backend := t.TempDir()
	frontend := filepath.Join(backend, "front")
	if err := os.MkdirAll(frontend, 0o755); err != nil {
		t.Fatal(err)
	}
	c, mainRow, compRow := sessionDispatchCase(t, backend, frontend, "sdispatch02")

	assertCommands(t, "嵌套时组件行该拿到自己那条", c.env.sessionCommandsFor(compRow), "npm run dev")
	assertCommands(t, "嵌套时主根行只留主根那条", c.env.sessionCommandsFor(mainRow), "java -jar app.jar")
}

func TestSessionCommandsForIsConservative(t *testing.T) {
	backend := t.TempDir()
	frontend := t.TempDir()

	t.Run("拿不到 cwd 表", func(t *testing.T) {
		c, _, compRow := sessionDispatchCase(t, backend, frontend, "scons01")
		c.env.Deps.CommandCwds = nil
		assertCommands(t, "没有 cwd 表时原样返回", c.env.sessionCommandsFor(compRow), "java -jar app.jar", "npm run dev")
	})

	t.Run("某条命令没有 cwd 记录", func(t *testing.T) {
		c, _, compRow := sessionDispatchCase(t, backend, frontend, "scons02")
		c.env.Deps.CommandCwds = func(string) map[string]string {
			return map[string]string{CommandCwdKey(sessionBackendArgv()): backend}
		}
		assertCommands(t, "没记录的命令必须留着", c.env.sessionCommandsFor(compRow), "npm run dev")
	})

	t.Run("cwd 不在任何 root 下", func(t *testing.T) {
		c, _, compRow := sessionDispatchCase(t, backend, frontend, "scons03")
		elsewhere := t.TempDir()
		c.env.Deps.CommandCwds = func(string) map[string]string {
			return map[string]string{
				CommandCwdKey(sessionBackendArgv()):  backend,
				CommandCwdKey(sessionFrontendArgv()): elsewhere,
			}
		}
		assertCommands(t, "归不到任何一行的命令必须留着", c.env.sessionCommandsFor(compRow), "npm run dev")
	})

	t.Run("一个会话只有一行", func(t *testing.T) {
		c := newMiddlewareCase(t, "", nil)
		mainRow := sessionRow("dmain000001", backend, "scons04")
		if err := registry.Deployed.Save(c.env.Deps.Home, []*registry.Item{mainRow}, "2026-10-15T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
		c.env.CommandsFn = func(string) ([]map[string]any, error) {
			return []map[string]any{{"argv": sessionBackendArgv()}, {"argv": sessionFrontendArgv()}}, nil
		}
		c.env.Deps.CommandCwds = func(string) map[string]string {
			return map[string]string{CommandCwdKey(sessionFrontendArgv()): frontend}
		}
		assertCommands(t, "一个会话一行时原样返回", c.env.sessionCommandsFor(mainRow), "java -jar app.jar", "npm run dev")
	})

	t.Run("自己那一行不在表里", func(t *testing.T) {
		c, _, _ := sessionDispatchCase(t, backend, frontend, "scons05")
		ghost := sessionRow("dghost00001", filepath.Join(t.TempDir(), "ghost"), "scons05")
		assertCommands(t, "自己的行不在表里时原样返回", c.env.sessionCommandsFor(ghost), "java -jar app.jar", "npm run dev")
	})
}

func TestSessionCommandsForBlankSessionIsEmpty(t *testing.T) {
	backend := t.TempDir()
	frontend := t.TempDir()
	c, _, _ := sessionDispatchCase(t, backend, frontend, "sdispatch03")
	blank := sessionRow("dmain000001", backend, "   ")
	assertCommands(t, "空会话号不该吸收任何命令", c.env.sessionCommandsFor(blank))
}

func TestRefreshStartCommandsKeepsComponentsSeparate(t *testing.T) {
	backend := t.TempDir()
	frontend := t.TempDir()
	c, mainRow, compRow := sessionDispatchCase(t, backend, frontend, "sdispatch04")

	compRow.Set("start_cmds", []any{pyjson.AsList(sessionFrontendArgv())})
	compRow.Set("start_cmd", pyjson.AsList(sessionFrontendArgv()))
	mainRow.Set("start_cmds", []any{pyjson.AsList(sessionBackendArgv())})
	mainRow.Set("start_cmd", pyjson.AsList(sessionBackendArgv()))

	assertCommands(t, "组件行的启动命令不许并进主项目的",
		c.env.RefreshStartCommands(compRow), "npm run dev")
	assertCommands(t, "主根行的启动命令不许并进组件的",
		c.env.RefreshStartCommands(mainRow), "java -jar app.jar")
}

func TestRefreshStartCommandsUsesSessionCommandsFor(t *testing.T) {
	raw, err := os.ReadFile("lifecycle.go")
	if err != nil {
		t.Fatalf("读 lifecycle.go 失败：%v", err)
	}
	text := string(raw)
	start := strings.Index(text, "func (e Env) RefreshStartCommands(item *registry.Item) [][]string {")
	if start < 0 {
		t.Fatal("找不到 `RefreshStartCommands` 函数")
	}
	body := text[start:]
	if end := strings.Index(body, "\n}\n"); end >= 0 {
		body = body[:end]
	}
	if !strings.Contains(body, "e.sessionCommandsFor(item)") {
		t.Error("`RefreshStartCommands` 必须走 `sessionCommandsFor`（按 cwd 把命令派回各自那一行）")
	}
	if strings.Contains(body, "SessionOpenCommands(") {
		t.Error("`RefreshStartCommands` 里不许再直接调 `SessionOpenCommands` —— 那是整会话的命令，" +
			"会让点组件行的「启动」把主项目的命令一起起起来（正是 v0.56.97 修掉的那条）")
	}
}
