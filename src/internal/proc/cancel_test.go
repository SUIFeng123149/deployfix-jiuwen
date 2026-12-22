package proc_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/proc"
)

// runCancelSh 跑一条真命令，并在 after 之后模拟「用户按了停止」。
//
// 与 `idle_test.go` 同一条纪律：真子进程、真管道、真时间。取消这件事的全部意义就是
// 「进程到底死了没有」——打桩只能证明我们调用了某个函数，证明不了它真的不在了。
func runCancelSh(t *testing.T, script string, after time.Duration) (*proc.StreamResult, error, time.Duration) {
	t.Helper()
	cancel := make(chan struct{})
	go func() {
		time.Sleep(after)
		close(cancel)
	}()
	start := time.Now()
	result, err := proc.RunStreaming([]string{sh, "-c", script}, proc.StreamOptions{
		Options: proc.Options{Timeout: 60 * time.Second},
		Cancel:  cancel,
	})
	return result, err, time.Since(start)
}

func TestCancelKillsTheCommandAndKeepsItsOutput(t *testing.T) {
	result, err, elapsed := runCancelSh(t, "echo working; sleep 30", 300*time.Millisecond)
	if !errors.Is(err, proc.ErrCancelled) {
		t.Fatalf("按下停止之后应当报 ErrCancelled，实际 err=%v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("按下停止之后 %v 才返回 —— 那不是「立刻砍」，是等命令自己跑完", elapsed)
	}
	if result == nil {
		t.Fatal("被取消时也要把已经收到的输出带回来")
	}
	if !strings.Contains(result.Stdout, "working") {
		t.Fatalf("取消前收到的输出丢了：%q", result.Stdout)
	}
	if !strings.Contains(err.Error(), "用户按了停止") {
		t.Fatalf("错误文案要说清是被谁停的：%q", err.Error())
	}
}

func TestCancelKillsTheWholeTree(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "alive.txt")
	// 孙进程睡 1.5s 后写标记：只杀直接子进程（sh）的话，它照样会把标记写出来。
	script := "( sleep 1.5; echo alive > " + marker + " ) & echo started; sleep 30"
	_, err, _ := runCancelSh(t, script, 400*time.Millisecond)
	if !errors.Is(err, proc.ErrCancelled) {
		t.Fatalf("应当报 ErrCancelled，实际 err=%v", err)
	}
	time.Sleep(2 * time.Second)
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("孙进程活下来了 —— 停止按钮只杀了直接子进程，整棵树没收到")
	}
}

func TestCancelNilMeansOff(t *testing.T) {
	result, err := proc.RunStreaming([]string{sh, "-c", "echo hi; sleep 0.6"}, proc.StreamOptions{
		Options: proc.Options{Timeout: 30 * time.Second},
	})
	if err != nil {
		t.Fatalf("没挂取消通道时不该有错：%v", err)
	}
	if !strings.Contains(result.Stdout, "hi") {
		t.Fatalf("输出不对：%q", result.Stdout)
	}
}
