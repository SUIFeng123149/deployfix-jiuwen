package tools

import (
	"strings"
	"testing"
	"time"
)

type countingFS struct {
	writes []string
	mkdirs []string
	files  map[string]string
}

func newCountingFS() *countingFS {
	return &countingFS{files: map[string]string{}}
}

func (f *countingFS) Exists(string) bool                 { return false }
func (f *countingFS) IsFile(string) bool                 { return false }
func (f *countingFS) IsDir(string) bool                  { return false }
func (f *countingFS) ReadBytes(string) ([]byte, error)   { return nil, nil }
func (f *countingFS) ReadText(p string) (string, error)  { return f.files[p], nil }
func (f *countingFS) Unlink(string) error                { return nil }
func (f *countingFS) Rename(string, string) error        { return nil }
func (f *countingFS) AllFiles(string, string) []string   { return nil }
func (f *countingFS) ReadDir(string) ([]DirEntry, error) { return nil, nil }

func (f *countingFS) WriteText(path, text string) error {
	f.writes = append(f.writes, path)
	f.files[path] = text
	return nil
}

func (f *countingFS) MkdirAll(path string) error {
	f.mkdirs = append(f.mkdirs, path)
	return nil
}

func TestRunIOPathsMatchWritesNumbering(t *testing.T) {
	for _, toolIndex := range []int{0, 7} {
		io := NewRunIO("/sess/s1", toolIndex)
		out, errPath := io.Paths("run", []string{"docker", "pull"})
		if !strings.HasSuffix(out, "-run.out") || !strings.HasSuffix(errPath, "-run.err") {
			t.Fatalf("文件后缀不对：%q / %q", out, errPath)
		}
		fs := newCountingFS()
		wout, werr, err := io.Write(Deps{FS: fs}, "run", []string{"docker", "pull"}, 0, "", "全文")
		if err != nil {
			t.Fatalf("Write 出错：%v", err)
		}
		if wout != out || werr != errPath {
			t.Errorf("运行期与收尾的文件不同源：Paths=(%q,%q) Write=(%q,%q)", out, errPath, wout, werr)
		}
		if toolIndex == 7 && !strings.Contains(out, "007-docker") {
			t.Errorf("编号口径丢了 ToolIndex：%q", out)
		}
		if toolIndex == 0 && !strings.Contains(out, "001-docker") {
			t.Errorf("ToolIndex=0 时应当退回 Counter+1：%q", out)
		}
	}
}

func TestLiveRunLogShortCommandWritesNothing(t *testing.T) {
	fs := newCountingFS()
	ctx := &ToolContext{IO: NewRunIO("/sess/s1", 3)}
	deps := Deps{FS: fs}
	live := startLiveRunLog(deps, ctx, []string{"echo", "hi"}, "/proj")
	if live == nil {
		t.Fatal("有 IO 句柄时 startLiveRunLog 不该返回 nil")
	}
	if len(fs.writes) != 0 || len(fs.mkdirs) != 0 {
		t.Fatalf("start 阶段就碰了文件系统：writes=%v mkdirs=%v", fs.writes, fs.mkdirs)
	}
	for i := 0; i < 5; i++ {
		live.add("line")
	}
	live.close()
	if len(fs.writes) != 0 || len(fs.mkdirs) != 0 {
		t.Fatalf("短命令不该在运行期落盘：writes=%v mkdirs=%v", fs.writes, fs.mkdirs)
	}
}

func TestLiveRunLogLongCommandFlushesDuringRun(t *testing.T) {
	fs := newCountingFS()
	ctx := &ToolContext{IO: NewRunIO("/sess/s1", 4)}
	live := startLiveRunLog(Deps{FS: fs}, ctx, []string{"mvn", "package"}, "/proj")
	for i := 0; i < liveFlushLines+1; i++ {
		live.add(strings.Repeat("x", 3))
	}
	if len(fs.writes) == 0 {
		t.Fatal("过了 flush 阈值还没落盘 ⇒ 运行期点详情仍会 404")
	}
	if len(fs.mkdirs) == 0 {
		t.Error("首次 flush 应当建 logs 目录（懒建）")
	}
	errPath := ""
	for _, w := range fs.writes {
		if strings.HasSuffix(w, "-run.err") {
			errPath = w
		}
	}
	if errPath == "" {
		t.Fatalf("没有写 .err：%v", fs.writes)
	}
	if !strings.Contains(fs.files[errPath], "xxx") {
		t.Errorf(".err 内容不对：%q", fs.files[errPath])
	}
	for _, w := range fs.writes {
		if strings.HasSuffix(w, "-run.out") && fs.files[w] != "" {
			t.Errorf(".out 必须是空串（收尾口径）：%q", fs.files[w])
		}
	}
}

func TestLiveRunLogNilWithoutIO(t *testing.T) {
	fs := newCountingFS()
	if live := startLiveRunLog(Deps{FS: fs}, &ToolContext{}, nil, "/proj"); live != nil {
		t.Error("没有 IO 句柄时应当返回 nil")
	}
	if live := startLiveRunLog(Deps{FS: fs}, nil, nil, "/proj"); live != nil {
		t.Error("ctx 为 nil 时应当返回 nil")
	}
	if len(fs.writes) != 0 || len(fs.mkdirs) != 0 {
		t.Error("这条路不该碰文件系统")
	}
}

func TestLiveRunLogAnnouncesTheLaunchLine(t *testing.T) {
	old := liveAnnounceAfter
	liveAnnounceAfter = 20 * time.Millisecond
	defer func() { liveAnnounceAfter = old }()

	root := t.TempDir()
	deps := System(SystemOptions{GateEnv: openGate})
	io := NewRunIO(root, 1)
	ctx := &ToolContext{IO: io}
	argv := []string{"sh", "-c", "sleep 30"}
	live := startLiveRunLog(deps, ctx, argv, "/srv/app")
	if live == nil {
		t.Fatal("有 IO 句柄时 startLiveRunLog 不该返回 nil")
	}
	defer live.close()

	_, errPath := io.Paths("run", argv)
	if _, err := deps.FS.ReadText(errPath); err == nil {
		t.Fatalf("宽限期还没到就落盘了（短命令会被多写一次）：%s", errPath)
	}
	time.Sleep(150 * time.Millisecond)
	text, err := deps.FS.ReadText(errPath)
	if err != nil {
		t.Fatalf("宽限期过了还没落盘 ⇒ 命令卡住时用户仍看不到「已启动」：%v", err)
	}
	if !strings.Contains(text, "已启动") || !strings.Contains(text, "sleep 30") {
		t.Fatalf("运行期日志没写清在跑什么：%q", text)
	}
	if !strings.Contains(text, "cwd=/srv/app") {
		t.Errorf("没写 cwd，用户不知道命令在哪个目录跑：%q", text)
	}
}
