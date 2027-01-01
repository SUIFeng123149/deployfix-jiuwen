package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

func TestReadFileReadsTheSessionsOwnLogsAndNamesTheTrueCause(t *testing.T) {
	home := t.TempDir()
	projectRoot := filepath.Join(home, "proj")
	sessionDir := filepath.Join(home, "sessions", "se10b382021")
	logDir := filepath.Join(sessionDir, "logs")
	if err := os.MkdirAll(logDir, 0o777); err != nil {
		t.Fatalf("建会话目录失败：%v", err)
	}
	logPath := filepath.Join(logDir, "bg-cmd-d4b95f.tmp")
	if err := os.WriteFile(logPath, []byte("hello from the session log\n"), 0o644); err != nil {
		t.Fatalf("写日志失败：%v", err)
	}
	ctx := &ToolContext{SessionDir: sessionDir}
	ctx.Project.Root = projectRoot
	deps := Deps{FS: systemFS{}, ExpandUser: func(path string) string { return path }}

	got := ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", logPath)), ctx)
	if !got.OK || !strings.Contains(got.Output, "hello from the session log") {
		t.Fatalf("会话自己的日志必须读得到：ok=%v output=%q", got.OK, got.Output)
	}

	outside := filepath.Join(home, "elsewhere", "x.txt")
	got = ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", outside)), ctx)
	if got.OK {
		t.Fatalf("越界路径不许读：%q", got.Output)
	}
	if !strings.HasPrefix(got.Output, "路径越界: ") || strings.Contains(got.Output, "或不存在") {
		t.Fatalf("越界的错因必须唯一且不含「或不存在」：%q", got.Output)
	}

	missing := filepath.Join(logDir, "bg-cmd-nope.tmp")
	got = ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", missing)), ctx)
	if got.OK || got.Output != "不存在: "+missing {
		t.Fatalf("白名单内缺失的文件要说「不存在」：%q", got.Output)
	}

	got = ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", logDir)), ctx)
	if got.OK || !strings.HasPrefix(got.Output, "不是文件: ") {
		t.Fatalf("目录必须仍旧回「不是文件」：%q", got.Output)
	}

	sibling := filepath.Join(home, "sessions", "sother00000", "logs", "x.log")
	got = ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", sibling)), ctx)
	if got.OK || !strings.HasPrefix(got.Output, "路径越界: ") {
		t.Fatalf("别的会话的目录不许开：%q", got.Output)
	}
	if got := ReadFile(deps, pyjson.NewObjectFrom(pyjson.F("path", filepath.Join(home, "deployed.json"))), ctx); got.OK {
		t.Fatalf("数据目录根不许开：%q", got.Output)
	}
}
