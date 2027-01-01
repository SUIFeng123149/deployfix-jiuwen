package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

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

	got := LogsFetch(deps, pyjson.NewObjectFrom(
		pyjson.F("source", "file"), pyjson.F("path", logPath)), ctx)
	if !got.OK || !strings.Contains(got.Output, "mini-api listening") {
		t.Fatalf("本会话的日志必须读得到：ok=%v output=%q", got.OK, got.Output)
	}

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

	outside := filepath.Join(home, "elsewhere", "x.log")
	got = LogsFetch(deps, pyjson.NewObjectFrom(
		pyjson.F("source", "file"), pyjson.F("path", outside)), ctx)
	if got.OK {
		t.Fatalf("越界路径不许读：%q", got.Output)
	}
	if !strings.HasPrefix(got.Output, "路径越界: ") || strings.Contains(got.Output, "日志文件不存在") {
		t.Fatalf("越界的错因必须唯一：%q", got.Output)
	}

	missing := filepath.Join(logDir, "bg-sh-nope.log")
	got = LogsFetch(deps, pyjson.NewObjectFrom(
		pyjson.F("source", "file"), pyjson.F("path", missing)), ctx)
	if got.OK || got.Output != "日志文件不存在: "+missing {
		t.Fatalf("白名单内缺失的文件仍旧说「日志文件不存在」：%q", got.Output)
	}

	sibling := filepath.Join(home, "sessions", "sother00000", "logs", "x.log")
	got = LogsFetch(deps, pyjson.NewObjectFrom(
		pyjson.F("source", "file"), pyjson.F("path", sibling)), ctx)
	if got.OK || !strings.HasPrefix(got.Output, "路径越界: ") {
		t.Fatalf("别的会话的目录不许开：%q", got.Output)
	}
}
