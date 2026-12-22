package tools

import (
	"strings"
	"testing"
	"time"
)

// 本文件钉 **"边跑边落盘"** 的两条不变量（v0.56.58，P2 的 RC3）：
//
//  1. 运行期写的文件 == 收尾写的文件（编号口径必须同源，否则用户点开看到的是另一个文件）；
//  2. **短命令零副作用**（不为"跑完就结束"的命令多写一个字节）—— 这条同时是 `tools` 金标
//     能继续逐字绿的前提（那一域把每一次 FS 调用都记进 `calls`）。
//
// 这里的"打桩"只打 **FS 记账**（判的就是"写了几次、写到哪"）；真 IO 在
// `internal/proc/stream_test.go`（真子进程 / 真管道 / 真时间）与真机探针里。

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

// TestRunIOPathsMatchWritesNumbering：运行期算出来的两个文件必须与收尾写的是**同一个**。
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

// TestLiveRunLogShortCommandWritesNothing：短命令（十来行、跑完即结束）**一次盘都不写**。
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

// TestLiveRunLogLongCommandFlushesDuringRun：长命令（≥ 一个 flush 阈值）**运行期就落了盘**，
// 且 `.out` 保持空串、`.err` 是已收到的行（收尾时 writeRunLog 会按既有口径重写）。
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

// TestLiveRunLogNilWithoutIO：没有落盘句柄（临时会话/无 IO）时**不建对象、不碰盘**。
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

// TestLiveRunLogAnnouncesTheLaunchLine：命令卡住（一个字都不输出）时，运行期文件也必须
// 已经存在，第一行写清「在跑什么、在哪个目录跑」。
//
// 这里**必须用真 FS，不能用 countingFS**：定时器在自己那条 goroutine 上写，测试同时在读，
// 假件的 map 没有锁 ⇒ `-race` 下是数据竞争；真文件读天然安全。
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
