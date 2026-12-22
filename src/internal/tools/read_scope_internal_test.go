package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// ⑩「会话读不到自己的日志且两个工具给两个错因」（v0.56.99，真机 se10b382021）：
// 模型去看自己刚起的进程日志（`~/.deployfix/sessions/<id>/logs/bg-cmd-*.tmp`），
// `read_file` 因为"不在项目根里"直接拒并说"路径越界或不存在"，而 `logs_fetch` 允许这一格、
// 说的是"日志文件不存在" —— 同一个路径两个工具两个错因，模型只好 `cmd /c type` 绕过去。
//
// 改后：① 会话**自己的**目录是只读工具的合法范围；② "越界"与"不存在"分开说，各只代表一种原因。
func TestReadFileReadsTheSessionsOwnLogsAndNamesTheTrueCause(t *testing.T) {
	home := t.TempDir()
	projectRoot := filepath.Join(home, "proj")
	sessionDir := filepath.Join(home, "sessions", "se10b382021")
	logDir := filepath.Join(sessionDir, "logs")
	if err := os.MkdirAll(logDir, 0o777); err != nil {
		t.Fatalf("建会话目录失败：%v", err)
	}
	// 日志文件名与真机一致：`.tmp`（进程还没退出，改名那一步没发生）
	logPath := filepath.Join(logDir, "bg-cmd-d4b95f.tmp")
	if err := os.WriteFile(logPath, []byte("hello from the session log\n"), 0o644); err != nil {
		t.Fatalf("写日志失败：%v", err)
	}
	ctx := &ToolContext{SessionDir: sessionDir}
	ctx.Project.Root = projectRoot
	deps := Deps{FS: systemFS{}, ExpandUser: func(path string) string { return path }}

	// ① 会话自己的日志：读得到（改前这里是"路径越界或不存在"）
	got := ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", logPath)), ctx)
	if !got.OK || !strings.Contains(got.Output, "hello from the session log") {
		t.Fatalf("会话自己的日志必须读得到：ok=%v output=%q", got.OK, got.Output)
	}

	// ② 真越界 ⇒ 只说"越界"，不许再并列"或不存在"
	outside := filepath.Join(home, "elsewhere", "x.txt")
	got = ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", outside)), ctx)
	if got.OK {
		t.Fatalf("越界路径不许读：%q", got.Output)
	}
	if !strings.HasPrefix(got.Output, "路径越界: ") || strings.Contains(got.Output, "或不存在") {
		t.Fatalf("越界的错因必须唯一且不含「或不存在」：%q", got.Output)
	}

	// ③ 在白名单里、但真的没有 ⇒ 说"不存在"（这正是真机上那个 `.tmp` 的实际状态）
	missing := filepath.Join(logDir, "bg-cmd-nope.tmp")
	got = ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", missing)), ctx)
	if got.OK || got.Output != "不存在: "+missing {
		t.Fatalf("白名单内缺失的文件要说「不存在」：%q", got.Output)
	}

	// ④ 目录仍旧是"不是文件"（既有语义一个字不改）
	got = ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", logDir)), ctx)
	if got.OK || !strings.HasPrefix(got.Output, "不是文件: ") {
		t.Fatalf("目录必须仍旧回「不是文件」：%q", got.Output)
	}

	// ⑤ 只开**本会话**的目录：别的会话 / 数据目录根仍旧读不到
	sibling := filepath.Join(home, "sessions", "sother00000", "logs", "x.log")
	got = ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", sibling)), ctx)
	if got.OK || !strings.HasPrefix(got.Output, "路径越界: ") {
		t.Fatalf("别的会话的目录不许开：%q", got.Output)
	}
	if got := ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", filepath.Join(home, "deployed.json"))), ctx); got.OK {
		t.Fatalf("数据目录根不许开：%q", got.Output)
	}
}
