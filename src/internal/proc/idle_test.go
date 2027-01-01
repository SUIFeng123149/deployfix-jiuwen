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

func runIdleSh(t *testing.T, script string, timeout time.Duration, idle time.Duration) (*proc.StreamResult, error) {
	t.Helper()
	return proc.RunStreaming([]string{sh, "-c", script}, proc.StreamOptions{
		Options:     proc.Options{Timeout: timeout},
		IdleTimeout: idle,
	})
}

func TestIdleWatchdogCutsASilentCommandAndKeepsItsOutput(t *testing.T) {
	start := time.Now()
	result, err := runIdleSh(t, "echo building; sleep 30", 30*time.Second, 400*time.Millisecond)
	elapsed := time.Since(start)
	if !errors.Is(err, proc.ErrIdle) {
		t.Fatalf("应当报 ErrIdle，实际 err=%v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("看门狗没起作用：%v 才返回（命令本身要睡 30s）", elapsed)
	}
	if result == nil {
		t.Fatalf("result 是 nil —— 砍之前收到的输出必须带回来")
	}
	if !strings.Contains(result.Stdout, "building") {
		t.Fatalf("部分输出丢了：Stdout=%q", result.Stdout)
	}
	if !strings.Contains(err.Error(), "没有任何输出") {
		t.Errorf("错误文案要说清是「没有输出」：%q", err.Error())
	}
}

func TestIdleWatchdogKillsTheWholeTree(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "alive.txt")
	script := "( sleep 1.5; echo alive > " + marker + " ) & echo started; sleep 30"
	if _, err := runIdleSh(t, script, 30*time.Second, 400*time.Millisecond); !errors.Is(err, proc.ErrIdle) {
		t.Fatalf("应当报 ErrIdle，实际 err=%v", err)
	}
	time.Sleep(2 * time.Second)
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("孙子进程还活着（%s 被写出来了）—— 砍的不是整棵进程树", marker)
	}
}

// TestIdleZeroMeansOff：`0` = 关掉看门狗（配置里 `agent.command_idle_timeout_s = 0` 就是这条）。
func TestIdleZeroMeansOff(t *testing.T) {
	result, err := runIdleSh(t, "echo hi; sleep 0.6", 20*time.Second, 0)
	if err != nil {
		t.Fatalf("看门狗关着不该报错：%v", err)
	}
	if result == nil || !strings.Contains(result.Stdout, "hi") {
		t.Fatalf("输出不对：%+v", result)
	}
}

func TestIdleWatchdogIsFedByActivity(t *testing.T) {
	script := "i=0; while [ $i -lt 8 ]; do echo tick$i; i=$((i+1)); sleep 0.15; done"
	result, err := runIdleSh(t, script, 20*time.Second, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("持续有输出的命令不该被砍：%v", err)
	}
	if result == nil || !strings.Contains(result.Stdout, "tick7") {
		t.Fatalf("输出不完整：%+v", result)
	}
}

func TestIdleTimeoutDoesNotSwallowTheRealTimeout(t *testing.T) {
	_, err := runIdleSh(t, "sleep 30", 600*time.Millisecond, 900*time.Millisecond)
	if !errors.Is(err, proc.ErrTimeout) {
		t.Fatalf("超时应当报 ErrTimeout，实际 err=%v", err)
	}
}
