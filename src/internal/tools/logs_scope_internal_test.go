package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// 下一轮候选 ②「logs_fetch 日志路径不一致」（v0.56.157，真机 s6b0cf12492）：
// 模型去取自己刚起的那个进程的日志，给的是绝对路径
// <数据目录>/sessions/<id>/logs/bg-sh-*.log。`read_file` / `list_dir` 在 v0.56.99 就把
// 「本会话目录」开成合法范围了，`logs_fetch` 漏了一格 —— 它回「日志文件不存在」，
// 而文件好端端躺在那里；模型当场改去 ls 再用 exec_command 绕。
//
// 改后：① 本会话目录也算白名单内；② 「越界」与「不存在」各只说一种原因。
func TestLogsFetchReadsTheSessionsOwnLogsAndNamesTheTrueCause(t *testing.T) {
	home := t.TempDir()
	projectRoot := filepath.Join(home, "proj")
	sessionDir := filepath.Join(home, "sessions", "s6b0cf12492")
	logDir := filepath.Join(sessionDir, "logs")
	if err := os.MkdirAll(logDir, 0o777); err != nil {
		t.Fatalf("建会话目录失败：%v", err)
	}
	logPath := filepath.Join(logDir, "bg-sh-79074-1793089845.log")
	if err := os.WriteFile(logPath, []byte("mini-api listening on http://127.0.0.1:18099/\n"), 0o644); err != nil {
		t.Fatalf("写日志失败：%v", err)
	}
	ctx := &ToolContext{SessionDir: sessionDir}
	ctx.Project.Root = projectRoot
	deps := Deps{FS: systemFS{}, ExpandUser: func(path string) string { return path }}

	// ① 真机原件：绝对路径指向本会话的日志 ⇒ 读得到（改前这里是「日志文件不存在」）
	got := LogsFetch(deps, pyjson.NewObjectFrom(
		pyjson.F("source", "file"), pyjson.F("path", logPath)), ctx)
	if !got.OK || !strings.Contains(got.Output, "mini-api listening") {
		t.Fatalf("本会话的日志必须读得到：ok=%v output=%q", got.OK, got.Output)
	}

	// ② 项目内的日志照旧能读（这一格不是新开出来的，别改坏）
	projLog := filepath.Join(projectRoot, "logs", "app.log")
	if err := os.MkdirAll(filepath.Dir(projLog), 0o777); err != nil {
		t.Fatalf("建项目日志目录失败：%v", err)
	}
	if err := os.WriteFile(projLog, []byte("line-1\nline-2\n"), 0o644); err != nil {
		t.Fatalf("写项目日志失败：%v", err)
	}
	got = LogsFetch(deps, pyjson.NewObjectFrom(
		pyjson.F("source", "file"), pyjson.F("path", projLog), pyjson.F("tail", 1)), ctx)
	if !got.OK || !strings.Contains(got.Output, "line-2") || strings.Contains(got.Output, "line-1") {
		t.Fatalf("项目日志照旧要能读、tail 照旧生效：ok=%v output=%q", got.OK, got.Output)
	}

	// ③ 真越界 ⇒ 只说「路径越界」，不许再并列「不存在」
	outside := filepath.Join(home, "elsewhere", "x.log")
	got = LogsFetch(deps, pyjson.NewObjectFrom(
		pyjson.F("source", "file"), pyjson.F("path", outside)), ctx)
	if got.OK {
		t.Fatalf("越界路径不许读：%q", got.Output)
	}
	if !strings.HasPrefix(got.Output, "路径越界: ") || strings.Contains(got.Output, "日志文件不存在") {
		t.Fatalf("越界的错因必须唯一：%q", got.Output)
	}

	// ④ 白名单内、但真的没有 ⇒ 老文案一个字不改（金标 logs_file_missing 冻着它）
	missing := filepath.Join(logDir, "bg-sh-nope.log")
	got = LogsFetch(deps, pyjson.NewObjectFrom(
		pyjson.F("source", "file"), pyjson.F("path", missing)), ctx)
	if got.OK || got.Output != "日志文件不存在: "+missing {
		t.Fatalf("白名单内缺失的文件仍旧说「日志文件不存在」：%q", got.Output)
	}

	// ⑤ 只开**本会话**的目录：别的会话照旧读不到
	sibling := filepath.Join(home, "sessions", "sother00000", "logs", "x.log")
	got = LogsFetch(deps, pyjson.NewObjectFrom(
		pyjson.F("source", "file"), pyjson.F("path", sibling)), ctx)
	if got.OK || !strings.HasPrefix(got.Output, "路径越界: ") {
		t.Fatalf("别的会话的目录不许开：%q", got.Output)
	}
}
