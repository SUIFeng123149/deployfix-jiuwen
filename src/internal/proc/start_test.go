package proc

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// `Start` 是**后台起进程**的唯一入口（已部署项目的本地启停走它）。
// 这里用真进程钉住三件事：① 输出真的落到给定的文件；② `Poll()` 在跑时是 false、退出后给出**真实退出码**；
// ③ 命令不存在时**报错**（调用方要把它翻成"启动失败：FileNotFoundError: …"）。

func TestStartWritesOutputAndReportsExitCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("用 sh 造后台进程，Windows 上不跑")
	}
	log := filepath.Join(t.TempDir(), "bg.log")
	handle, err := os.Create(log)
	if err != nil {
		t.Fatal(err)
	}
	child, err := Start([]string{"sh", "-c", "echo hello-from-child; sleep 0.4; exit 7"}, Options{}, handle)
	_ = handle.Close()
	if err != nil {
		t.Fatalf("Start 失败：%v", err)
	}
	if child.PID() <= 0 {
		t.Fatalf("pid 不对：%d", child.PID())
	}
	if _, exited := child.Poll(); exited {
		t.Fatal("刚起的进程不该已经退出")
	}
	if code := child.Wait(); code != 7 {
		t.Fatalf("退出码应为 7，实得 %d", code)
	}
	if code, exited := child.Poll(); !exited || code != 7 {
		t.Fatalf("退出后 Poll 应为 (7,true)，实得 (%d,%v)", code, exited)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hello-from-child") {
		t.Fatalf("子进程输出没进日志文件：%q", string(data))
	}
}

func TestStartMissingBinaryReturnsError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("用不存在的裸名，Windows 上跑不到同一个错误类型")
	}
	child, err := Start([]string{"definitely-not-a-real-binary-42"}, Options{}, nil)
	if err == nil || child != nil {
		t.Fatalf("找不到命令时应当返回 (nil, error)，实得 (%v, %v)", child, err)
	}
}

func TestStartRejectsEmptyArgs(t *testing.T) {
	if _, err := Start(nil, Options{}, nil); err == nil {
		t.Fatal("空 argv 应当报错")
	}
}

func TestStartUsesDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("用 sh/pwd，Windows 上不跑")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "cwd.log")
	handle, err := os.Create(log)
	if err != nil {
		t.Fatal(err)
	}
	child, err := Start([]string{"sh", "-c", "pwd > cwd.txt"}, Options{Dir: dir}, handle)
	_ = handle.Close()
	if err != nil {
		t.Fatal(err)
	}
	child.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(dir, "cwd.txt")); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("子进程没有在给定工作目录里落文件（Dir 没生效？）")
}
