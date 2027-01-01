package proc_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"deployfix/src/internal/proc"
)

// sh 是本机 POSIX shell 的入口（这几个用例只在 Linux/CI 上跑：闸门不做 `GOOS=windows go test`）。
const sh = "/bin/sh"

func runSh(t *testing.T, script string, timeout time.Duration, onLine func(string)) (*proc.StreamResult, error) {
	t.Helper()
	return proc.RunStreaming([]string{sh, "-c", script},
		proc.StreamOptions{Options: proc.Options{Timeout: timeout}, OnLine: onLine})
}

func TestRunStreamingEmitsBeforeExit(t *testing.T) {
	var (
		mu    sync.Mutex
		times []time.Time
		lines []string
	)
	start := time.Now()
	result, err := runSh(t, "echo first; echo second; sleep 1.2; echo third", 20*time.Second,
		func(line string) {
			mu.Lock()
			defer mu.Unlock()
			times = append(times, time.Now())
			lines = append(lines, line)
		})
	done := time.Now()
	if err != nil {
		t.Fatalf("RunStreaming 出错：%v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lines) != 3 || lines[0] != "first" || lines[2] != "third" {
		t.Fatalf("事件流的行不对：%v", lines)
	}
	if len(times) != 3 {
		t.Fatalf("回调次数 %d（期望 3）", len(times))
	}
	lead := done.Sub(times[0])
	if lead < 600*time.Millisecond {
		t.Errorf("第一条输出离进程退出只差 %v ⇒ 不是流式（是跑完补发）", lead)
	}
	if lead > 3*time.Second {
		t.Errorf("第一条输出离退出 %v —— 太晚了，管道读线程没跟上", lead)
	}
	if !strings.Contains(result.Stdout, "first\n") || !strings.Contains(result.Stdout, "third\n") {
		t.Errorf("全量输出不完整：%q", result.Stdout)
	}
	_ = start
}

func TestRunStreamingSplitsCarriageReturns(t *testing.T) {
	var lines []string
	result, err := runSh(t, `printf 'a\rb\rc\r\nd\n'`, 10*time.Second,
		func(line string) { lines = append(lines, line) })
	if err != nil {
		t.Fatalf("RunStreaming 出错：%v", err)
	}
	want := []string{"a", "b", "c", "d"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Errorf("`\\r` / `\\r\\n` 切分不对：got %v want %v", lines, want)
	}
	if result.Stdout != "a\rb\rc\r\nd\n" {
		t.Errorf("全量输出被改了：%q", result.Stdout)
	}
}

func TestRunStreamingMergesStdoutAndStderr(t *testing.T) {
	var lines []string
	_, err := runSh(t, `echo out1; echo err1 >&2; echo out2`, 10*time.Second,
		func(line string) { lines = append(lines, line) })
	if err != nil {
		t.Fatalf("RunStreaming 出错：%v", err)
	}
	if got := strings.Join(lines, "|"); got != "out1|err1|out2" {
		t.Errorf("两条流没有按到达顺序合并：%q（期望 out1|err1|out2）", got)
	}
}

func TestRunStreamingTimeout(t *testing.T) {
	begin := time.Now()
	_, err := runSh(t, "sleep 30", 700*time.Millisecond, nil)
	elapsed := time.Since(begin)
	if !errors.Is(err, proc.ErrTimeout) {
		t.Fatalf("期望 ErrTimeout，实际 %v", err)
	}
	if elapsed > 6*time.Second {
		t.Errorf("超时后 %v 才回来 —— kill/回收有问题", elapsed)
	}
}

// TestRunStreamingExitCodeAndNotFound：退出码与"起不来"两条语义与 `RunText` 一致。
func TestRunStreamingExitCodeAndNotFound(t *testing.T) {
	result, err := runSh(t, "echo boom >&2; exit 7", 10*time.Second, nil)
	if err != nil {
		t.Fatalf("非零退出不该回 error（不 check）：%v", err)
	}
	if result.ReturnCode != 7 {
		t.Errorf("退出码 %d（期望 7）", result.ReturnCode)
	}
	if !strings.Contains(result.Stdout, "boom") {
		t.Errorf("stderr 没被合并进来：%q", result.Stdout)
	}
	if _, err := proc.RunStreaming([]string{"definitely-not-a-real-binary-xyz"}, proc.StreamOptions{}); err == nil {
		t.Error("可执行文件不存在必须回 error（调用方据此给可行动提示）")
	}
}

func TestRunStreamingSurvivesPanickingOnLine(t *testing.T) {
	var (
		mu   sync.Mutex
		seen []string
	)
	onLine := func(line string) {
		mu.Lock()
		seen = append(seen, line)
		mu.Unlock()
		if strings.Contains(line, "boom") {
			panic("订阅者炸了（这个 panic 不许打死进程）")
		}
	}
	result, err := runSh(t, "echo before; echo boom; echo after", 10*time.Second, onLine)
	if err != nil {
		t.Fatalf("订阅者 panic 不该让 RunStreaming 出错：%v", err)
	}
	mu.Lock()
	got := strings.Join(seen, ",")
	mu.Unlock()
	for _, want := range []string{"before", "boom", "after"} {
		if !strings.Contains(got, want) {
			t.Errorf("抛错之后的行也必须继续回调，少了 %q（实际收到 %q）", want, got)
		}
	}
	for _, want := range []string{"before", "boom", "after"} {
		if !strings.Contains(result.Stdout, want) {
			t.Errorf("全量输出不许受影响，少了 %q：%q", want, result.Stdout)
		}
	}
}

func TestRunStreamingMatchesRunTextContent(t *testing.T) {
	script := "echo alpha; echo beta >&2; echo gamma"
	streamed, err := runSh(t, script, 10*time.Second, nil)
	if err != nil {
		t.Fatalf("RunStreaming 出错：%v", err)
	}
	buffered, err := proc.RunText([]string{sh, "-c", script}, proc.Options{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("RunText 出错：%v", err)
	}
	want := map[string]bool{"alpha": true, "beta": true, "gamma": true}
	for _, got := range []string{streamed.Stdout, buffered.Stdout + buffered.Stderr} {
		for line := range want {
			if !strings.Contains(got, line) {
				t.Errorf("输出里少了 %q：%q", line, got)
			}
		}
	}
}

func TestRunStreamingDoesNotWaitForeverForAGrandchild(t *testing.T) {
	start := time.Now()
	result, err := runSh(t, "echo before; sleep 6 & echo after", 30*time.Second, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RunStreaming 出错：%v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("进程退出后又等了 %v —— 收尾没有界（孙进程攥着写端时就是无限等）", elapsed)
	}
	if !result.DrainCut {
		t.Errorf("没等到 EOF 却没标 DrainCut —— 调用方会以为输出是全的")
	}
	if result.ReturnCode != 0 {
		t.Errorf("退出码 %d（期望 0）—— 「输出没收全」不是「命令失败」", result.ReturnCode)
	}
	for _, want := range []string{"before", "after"} {
		if !strings.Contains(result.Stdout, want) {
			t.Errorf("已经收到的输出丢了 %q：%q", want, result.Stdout)
		}
	}
	// 无超时的调用保持老语义：正常命令读到 EOF，不该被误标成"没收干净"。
	plain, err := runSh(t, "echo hi", 0, nil)
	if err != nil {
		t.Fatalf("无超时那条路出错：%v", err)
	}
	if plain.DrainCut {
		t.Errorf("管道正常 EOF 却标了 DrainCut：%+v", plain)
	}
}
