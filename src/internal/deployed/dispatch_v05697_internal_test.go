package deployed

// v0.56.97（在册候选②）：**一个会话对应多行登记**时，会话里"还开着"的命令必须按 `cwd`
// 派回各自那一行 —— 否则点组件行的「启动」会把主项目的命令一起起起来（反之亦然）。
//
// 现场形状（v0.56.96 的组件分派写出来的样子，真机验收 `accept_v05696.sh` 第七段）：
//
//	deployed.json  两行共享同一个 session_id
//	  主根行 root=<backend>    start_cmds=[[java -jar app.jar]]
//	  组件行 root=<frontend>   start_cmds=[[npm run dev]]
//	procs.json     两行的 root 恒是主根，只有 cwd 分岔
//	  行1 cwd=<backend>   argv=[java -jar app.jar]
//	  行2 cwd=<frontend>  argv=[npm run dev]
//
// 归属判据只有一条**事实来源**：`Deps.CommandCwds`（v0.56.83 记的"每条命令真跑过的 cwd"）。
// 保守之处是判据的另一半 —— 拿不到事实时**原样返回**：宁可多留一条，也不凭空丢掉一条启动命令。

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

// sessionRow 造一行登记（只填归属判据真正要读的那几格）。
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

// assertCommands 断言命令列表与期望逐条相同（顺序也是判据：会话顺序 = 真实启动顺序）。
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

// TestSessionCommandsForKeepsOnlyOwnComponentCommands 是本轮落点的正题：
// 组件行只吸收"真跑在组件根下"的命令，主根行只吸收主根的 —— 两条谁也不许越界。
func TestSessionCommandsForKeepsOnlyOwnComponentCommands(t *testing.T) {
	backend := t.TempDir()
	frontend := t.TempDir()
	c, mainRow, compRow := sessionDispatchCase(t, backend, frontend, "sdispatch01")

	assertCommands(t, "组件行只该吸收自己的命令", c.env.sessionCommandsFor(compRow), "npm run dev")
	assertCommands(t, "主根行只该吸收自己的命令", c.env.sessionCommandsFor(mainRow), "java -jar app.jar")
}

// TestSessionCommandsForDeepestRootWins：组件套在主项目里面时（`<backend>/front`），
// 落在组件里的命令归**最深**那一行 —— 否则组件行永远拿不到自己的命令（主根把它截走）。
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

// TestSessionCommandsForIsConservative 是判据的另一半：**没有事实就不许猜**。
// 三种"拿不到事实"的形状都必须原样返回（老行为逐字节不变）。
func TestSessionCommandsForIsConservative(t *testing.T) {
	backend := t.TempDir()
	frontend := t.TempDir()

	// ① 整个 cwd 表都没有（会话记录没了 / 手搓 Env / 金标）。
	t.Run("拿不到 cwd 表", func(t *testing.T) {
		c, _, compRow := sessionDispatchCase(t, backend, frontend, "scons01")
		c.env.Deps.CommandCwds = nil
		assertCommands(t, "没有 cwd 表时原样返回", c.env.sessionCommandsFor(compRow), "java -jar app.jar", "npm run dev")
	})

	// ② 某条命令没有 cwd 记录。
	t.Run("某条命令没有 cwd 记录", func(t *testing.T) {
		c, _, compRow := sessionDispatchCase(t, backend, frontend, "scons02")
		c.env.Deps.CommandCwds = func(string) map[string]string {
			return map[string]string{CommandCwdKey(sessionBackendArgv()): backend}
		}
		// 前端那条没有事实 ⇒ 留着；主根那条有事实且归主根 ⇒ 摘掉。
		assertCommands(t, "没记录的命令必须留着", c.env.sessionCommandsFor(compRow), "npm run dev")
	})

	// ③ 命令的 cwd 不在任何一行 root 下（例如跑在 /tmp 里的一次性命令）。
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

	// ④ 会话只有一行登记（绝大多数老项目）—— 老行为。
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

	// ⑤ 被点的那一行自己不在表里（照理不该发生，但不能因此把命令全丢了）。
	t.Run("自己那一行不在表里", func(t *testing.T) {
		c, _, _ := sessionDispatchCase(t, backend, frontend, "scons05")
		ghost := sessionRow("dghost00001", filepath.Join(t.TempDir(), "ghost"), "scons05")
		assertCommands(t, "自己的行不在表里时原样返回", c.env.sessionCommandsFor(ghost), "java -jar app.jar", "npm run dev")
	})
}

// TestSessionCommandsForBlankSessionIsEmpty：会话号是空 / 空白 ⇒ 一条都不吸收（不去查库）。
func TestSessionCommandsForBlankSessionIsEmpty(t *testing.T) {
	backend := t.TempDir()
	frontend := t.TempDir()
	c, _, _ := sessionDispatchCase(t, backend, frontend, "sdispatch03")
	blank := sessionRow("dmain000001", backend, "   ")
	assertCommands(t, "空会话号不该吸收任何命令", c.env.sessionCommandsFor(blank))
}

// TestRefreshStartCommandsKeepsComponentsSeparate 是**端到端**那一条：
// 两行都已经记着自己的命令时，各自 `RefreshStartCommands` 之后**还是只有自己的**
// （这正是用户看到的「点组件行的启动，却起了两份、前端端口冲突」那条现场）。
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

// TestRefreshStartCommandsUsesSessionCommandsFor 是**接线守卫**：`RefreshStartCommands`
// 必须走 `sessionCommandsFor`（按 cwd 派回各自那一行），不许退回裸的 `SessionOpenCommands`。
//
// 为什么只能源码级：`deployed` 金标域的 `refresh_start` 三条用例都是**一个会话一行**
// （没有组件概念），两种写法在它们那里结果完全相同 ⇒ 行为判据看不出来。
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
