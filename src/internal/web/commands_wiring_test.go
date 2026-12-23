package web_test

// v0.56.98：`deployed.Env.CommandsFn` 的**生产接线**判据（真装配 + 真 HTTP 动作面）。
//
// # 缺口形状（本轮修的就是它）
//
// `deployed.SystemEnv`（`internal/deployed/actions.go:110-118`）**不设** `CommandsFn`，
// 而 `internal/web` 此前也没接 ⇒ 生产上它恒为 nil ⇒ `deployed.SessionOpenCommands`
// 进门第一句 `if sid == "" || env.CommandsFn == nil { return [][]string{} }`
// （`internal/deployed/lifecycle.go:823-830`）⇒ 参考实现 v0.56.46 的
// **「老登记自愈」**与 v0.56.97 的**「按 cwd 只收自己那一行」**在生产里一次都没跑过。
//
// # 为什么 `internal/deployed` 域的判据抓不到
//
// 那一域（含 v0.56.97 新增的九条）**自己注入** `env.CommandsFn` 假件 ⇒ 它们证明的是
// "这一层算得对"，证明不了"生产把它接上了"——`go-lessons` 第 218 条那个形状
// （判据在、分支没被走到）。只有**真 `web.Build` + 真 `sessions.db` +
// 真 `transcript.jsonl` + 真 `POST /api/v1/deployed/{id}/start`** 这条链才现形。
//
// # 判据形状（刻意避开"真起进程"）
//
// 两行的 `root` **刻意都不存在**：`localStart` 的次序是"先 `RefreshStartCommands` 写盘、
// 再 `registry.StartCommands`、再 `!isDir(cwd)` 当场返回「工程目录不在了」"
// （`internal/deployed/lifecycle.go:242-267`）⇒ 写盘照做、**一条命令都不 spawn**。
// 我们核的就是**写盘结果**：登记表里 `start_cmds` 到底吸收了哪几条。
//
// 判别式（这是"接没接上"唯一能分辨的地方）：会话里有**属于自己这一行、但登记里没有**的
// 命令 ⇒ 接上了才写盘；没接上时 `sessionCmds` 是空表 ⇒ `merged == cmds` ⇒ **不写盘**。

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

// wiringSaveRows 用**生产写面**把两行写进登记表（不手写 JSON）。
func wiringSaveRows(t *testing.T, home string, rows []*registry.Item) {
	t.Helper()
	if err := registry.Deployed.Save(home, rows, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("写登记表失败：%v", err)
	}
}

// wiringCommands 读回某一行的 `start_cmds`（折成 `"a b c"` 形状，便于逐条比）。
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

// TestDeployedStartAbsorbsOnlyItsOwnSessionCommands：**核心判据**。
//
// 现场：一个会话两行登记（主项目 + 接入的组件），共享同一个 `session_id`。
// 会话里有四条还开着的命令，按**真跑过的 cwd** 分属两行：
//
//		java -jar main.jar   → <home>/main          （主项目自己的）
//	  python -m http.server → <home>/main/tools    （也归主项目；登记里没有 ⇒ 自愈要补上）
//	  npm run dev          → <home>/main/front     （组件的）
//	  pnpm build           → <home>/main/front/sub （也归组件；登记里没有 ⇒ 自愈要补上）
//
// 于是两条断言的**交叉**才说明问题：
//   - 各自吸收**属于自己**的那条新命令（= 接线真的生效了、v0.56.46 的自愈活了）；
//   - 各自**不吸收**对方的（= v0.56.97 的 cwd 过滤在生产里也生效了）。
func TestDeployedStartAbsorbsOnlyItsOwnSessionCommands(t *testing.T) {
	home := t.TempDir()
	mainRoot := filepath.Join(home, "main")
	compRoot := filepath.Join(mainRoot, "front")
	const sid = "swire00001"

	// ① 两行登记：主项目只有 java，组件只有 npm（两边都"缺一条" ⇒ 自愈有东西可补）。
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

	// ② 会话记录：**每条命令真跑过的 cwd**（v0.56.83 的事实来源，也是本轮归属判据的唯一输入）。
	//    注意两个 root 目录**都不建**（见文件头"判据形状"）。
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

	// ③ 真装配（`web.Build`，`Sessions` 由夹具真开一份）。接线就在 `Build` 里。
	system := buildTestSystemAt(t, home, nil)

	// ④ 真会话库：四条命令都**没有退出码** = "会话结束时还开着"（`SessionOpenCommands` 只收这些）。
	//    用 `System` 自己那个句柄写 —— 与 `sessionCommandsReader` 读的是**同一个连接**。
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

	// ⑤ 点「启动」——这就是生产上唯一会走到 `RefreshStartCommands` 的那条路。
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
	// 判据顺带钉住"没真的起进程"：root 不在 ⇒ 写盘之后当场返回这一句。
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
