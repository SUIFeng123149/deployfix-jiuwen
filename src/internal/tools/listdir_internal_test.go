package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// newListDirContext 造一个真目录树：项目根 + 若干文件/子目录（含一个**空目录**）。
func newListDirContext(t *testing.T) (Deps, *ToolContext, string) {
	t.Helper()
	home := t.TempDir()
	projectRoot := filepath.Join(home, "proj")
	for _, dir := range []string{"conf", "empty-mount", "src"} {
		if err := os.MkdirAll(filepath.Join(projectRoot, dir), 0o777); err != nil {
			t.Fatalf("建目录失败：%v", err)
		}
	}
	for _, name := range []string{"README.md", "app.py", "conf/nginx.conf", "src/main.go"} {
		path := filepath.Join(projectRoot, filepath.FromSlash(name))
		if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
			t.Fatalf("写文件失败：%v", err)
		}
	}
	ctx := &ToolContext{}
	ctx.Project.Root = projectRoot
	deps := Deps{FS: systemFS{}, ExpandUser: func(path string) string { return path }}
	return deps, ctx, projectRoot
}

// ⑫「没有列目录工具」（v0.56.108 P1-⑥，审计 tool-design-audit.md §3 硬缺口 1）：
// 改前只有 read_file（对目录回「不是文件」）与 search（rglob，只给命中行）⇒
// 模型看不见"目录里到底有什么"，为了 ls 只能 exec_command 过审批。
//
// 四条判据：
//   - 一层、不递归（子目录里的文件不许出现）；
//   - 目录名以 `/` 结尾，**空目录也要出现**（挂载点是不是空的，这正是历史真 bug 的形态）；
//   - 顺序可复现（目录在前、各自字典序）；
//   - 越界 / 不存在 / 不是目录 三种错因分开说。
func TestListDirShowsOneLevelIncludingEmptyDirs(t *testing.T) {
	deps, ctx, _ := newListDirContext(t)

	got := ListDir(deps, pyjson.NewObjectFrom(), ctx)
	if !got.OK {
		t.Fatalf("列项目根失败：%q", got.Output)
	}
	lines := strings.Split(got.Output, "\n")
	if len(lines) < 2 {
		t.Fatalf("输出形状不对：%q", got.Output)
	}
	if want := "目录: .（5 项）"; lines[0] != want {
		t.Fatalf("首行应为 %q，得到 %q", want, lines[0])
	}
	want := []string{"conf/", "empty-mount/", "src/", "README.md", "app.py"}
	if strings.Join(lines[1:], ",") != strings.Join(want, ",") {
		t.Fatalf("条目顺序/形状不对\n want: %v\n got : %v", want, lines[1:])
	}
	// 不递归：`conf/nginx.conf`、`src/main.go` 绝不能出现在这一层
	if strings.Contains(got.Output, "nginx.conf") || strings.Contains(got.Output, "main.go") {
		t.Fatalf("列目录不许递归：%q", got.Output)
	}
	// 空目录必须看得见（AllFiles 的 rglob 对它是瞎的）
	if !strings.Contains(got.Output, "empty-mount/") {
		t.Fatalf("空目录必须出现在结果里：%q", got.Output)
	}

	// 子目录：路径相对项目根，仍是"一层"
	sub := ListDir(deps, pyjson.NewObjectFrom(pyjson.F("path", "conf")), ctx)
	if !sub.OK || !strings.Contains(sub.Output, "目录: conf（1 项）") ||
		!strings.Contains(sub.Output, "nginx.conf") {
		t.Fatalf("列子目录结果不对：ok=%v output=%q", sub.OK, sub.Output)
	}

	// 空目录单独列：如实说 0 项
	empty := ListDir(deps, pyjson.NewObjectFrom(pyjson.F("path", "empty-mount")), ctx)
	if !empty.OK || !strings.Contains(empty.Output, "（0 项）") || !strings.Contains(empty.Output, "空目录") {
		t.Fatalf("空目录要如实说 0 项：ok=%v output=%q", empty.OK, empty.Output)
	}
}

// 三种错因各说各的（与 read_file 的分工一致：说清**一个**原因，别并列）。
func TestListDirNamesTheTrueCause(t *testing.T) {
	deps, ctx, projectRoot := newListDirContext(t)

	// ① 是文件，不是目录 ⇒ 明确指向 read_file
	file := ListDir(deps, pyjson.NewObjectFrom(pyjson.F("path", "README.md")), ctx)
	if file.OK || !strings.HasPrefix(file.Output, "不是目录: ") || !strings.Contains(file.Output, "read_file") {
		t.Fatalf("是文件时要说「不是目录」并指向 read_file：%q", file.Output)
	}

	// ② 在白名单里、但真的没有 ⇒ 「不存在」
	missing := ListDir(deps, pyjson.NewObjectFrom(pyjson.F("path", "nope")), ctx)
	wantMissing := "不存在: " + filepath.Join(projectRoot, "nope")
	if missing.OK || missing.Output != wantMissing {
		t.Fatalf("缺失目录要说「不存在」：want %q got %q", wantMissing, missing.Output)
	}

	// ③ 真越界 ⇒ 只说「路径越界」，不许并列「或不存在」
	outside := ListDir(deps, pyjson.NewObjectFrom(pyjson.F("path", "../elsewhere")), ctx)
	if outside.OK || !strings.HasPrefix(outside.Output, "路径越界: ") ||
		strings.Contains(outside.Output, "或不存在") {
		t.Fatalf("越界的错因必须唯一：%q", outside.Output)
	}
}

// 本会话目录也列得到（与 `read_file` 同一套两块白名单）——
// 模型看自己刚起的后台进程日志目录时，不该只能靠 read_file 撞文件名。
func TestListDirReadsTheSessionsOwnDir(t *testing.T) {
	home := t.TempDir()
	sessionDir := filepath.Join(home, "sessions", "s1")
	logDir := filepath.Join(sessionDir, "logs")
	if err := os.MkdirAll(logDir, 0o777); err != nil {
		t.Fatalf("建会话目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "bg-cmd-1.log"), []byte("x\n"), 0o644); err != nil {
		t.Fatalf("写日志失败：%v", err)
	}
	ctx := &ToolContext{SessionDir: sessionDir}
	ctx.Project.Root = filepath.Join(home, "proj")
	deps := Deps{FS: systemFS{}, ExpandUser: func(path string) string { return path }}

	got := ListDir(deps, pyjson.NewObjectFrom(pyjson.F("path", logDir)), ctx)
	if !got.OK || !strings.Contains(got.Output, "bg-cmd-1.log") {
		t.Fatalf("会话自己的目录必须列得到：ok=%v output=%q", got.OK, got.Output)
	}
	// 相对路径仍按项目根解析（与 `read_file` 同口径）：会话目录要**给绝对路径**
	sess := ListDir(deps, pyjson.NewObjectFrom(pyjson.F("path", sessionDir)), ctx)
	if !sess.OK || !strings.Contains(sess.Output, "logs/") {
		t.Fatalf("会话根目录必须列得到：ok=%v output=%q", sess.OK, sess.Output)
	}
}

// max_entries 截断：显式标注省略项数，且 hint 指向"分层看"而不是"调大就行"。
func TestListDirIsCapped(t *testing.T) {
	deps, ctx, _ := newListDirContext(t)
	got := ListDir(deps, pyjson.NewObjectFrom(pyjson.F("max_entries", 2)), ctx)
	if !got.OK {
		t.Fatalf("列目录失败：%q", got.Output)
	}
	if !strings.Contains(got.Output, "[截断 后 3 项") {
		t.Fatalf("超限要显式标注省略项数：%q", got.Output)
	}
}

// 生产 FS 的 `ReadDir` 只列一层、且空目录返回空切片（不是 nil、不报错）。
func TestSystemFSReadDirIsOneLevel(t *testing.T) {
	deps, ctx, projectRoot := newListDirContext(t)
	entries, err := deps.FS.ReadDir(projectRoot)
	if err != nil {
		t.Fatalf("ReadDir 失败：%v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("一层应有 5 项（3 目录 + 2 文件），得到 %d：%v", len(entries), entries)
	}
	empty, err := deps.FS.ReadDir(filepath.Join(ctx.Project.Root, "empty-mount"))
	if err != nil {
		t.Fatalf("空目录不应报错：%v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("空目录应为 0 项：%v", empty)
	}
}
