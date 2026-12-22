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

// 本文件钉的是 v0.56.161 的**空闲看门狗**：前台命令连续 N 秒零字节输出就砍掉整棵进程树。
//
// 它要解决的现场（真机 session sbc66c7cd69）：模型给了 `node -e "while(true){}"`，一句输出都没有，
// 于是一路自旋到 1500s 的命令超时上限，CPU 烧了 678.9s、墙钟 735s。
//
// 铁律同 stream_test.go：**真子进程、真管道、真时间**。

func runIdleSh(t *testing.T, script string, timeout time.Duration, idle time.Duration) (*proc.StreamResult, error) {
	t.Helper()
	return proc.RunStreaming([]string{sh, "-c", script}, proc.StreamOptions{
		Options:     proc.Options{Timeout: timeout},
		IdleTimeout: idle,
	})
}

// TestIdleWatchdogCutsASilentCommandAndKeepsItsOutput：零输出 400ms 就砍，且**砍之前收到的输出要带回来**。
//
// 为什么必须断言部分输出：模型靠它判断"卡在哪一步"。只报"被砍了"等于把唯一线索扔了。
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

// TestIdleWatchdogKillsTheWholeTree：孙子进程也要死。
//
// 判据用"留言文件"：子 shell 后台跑 `sleep 1.5; echo alive > 文件`，若只杀直接子进程，
// 1.5s 后文件会出现。管道/进程组没接管的话这里必红（与 tree.go 的 Job Object / 进程组同一判据）。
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

// TestIdleWatchdogIsFedByActivity：有输出就不砍 —— 判据是**字节**，不是"有没有换行"。
//
// 这条防的是"把阈值当成总时长"：命令跑了 1.2s（远超 500ms 阈值），但每 150ms 都有输出 ⇒ 不许砍。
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

// TestIdleTimeoutDoesNotSwallowTheRealTimeout：配了看门狗之后，**超时仍然是超时**。
//
// 两者都会 cancel 子进程的 ctx，最容易写错的方向就是"看门狗一开，超时全被报成空闲"。
func TestIdleTimeoutDoesNotSwallowTheRealTimeout(t *testing.T) {
	_, err := runIdleSh(t, "sleep 30", 600*time.Millisecond, 900*time.Millisecond)
	if !errors.Is(err, proc.ErrTimeout) {
		t.Fatalf("超时应当报 ErrTimeout，实际 err=%v", err)
	}
}
