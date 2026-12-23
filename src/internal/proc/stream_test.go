package proc_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"deployfix/src/internal/proc"
)

// 本文件钉的是 **`RunStreaming` 的"实时性"**（v0.56.58，用户报的
// 「长下载只有运行中、完全没显示输出」）。
//
// 铁律：**真子进程、真管道、真时间**（不许打桩）—— 这一族 bug 正是"打桩测试永远绿"
// 才漏到用户那里的（`RunText` 当年就是这么"内容完全正确、时间点完全错误"）。

// sh 是本机 POSIX shell 的入口（这几个用例只在 Linux/CI 上跑：闸门不做 `GOOS=windows go test`）。
const sh = "/bin/sh"

func runSh(t *testing.T, script string, timeout time.Duration, onLine func(string)) (*proc.StreamResult, error) {
	t.Helper()
	return proc.RunStreaming([]string{sh, "-c", script},
		proc.StreamOptions{Options: proc.Options{Timeout: timeout}, OnLine: onLine})
}

// TestRunStreamingEmitsBeforeExit 是**决定性判据**：第一条输出必须在进程**退出之前**就到。
//
// 打点方式：回调里记时间、命令末尾 `sleep 1.2` —— 若实现是"跑完再补发"，
// 三条回调的时间戳会全部挤在退出那一刻（差值 < 0.2s）；流式实现下第一条会早 ~1.2s。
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
	// 全量输出也必须一个字节不少（口径 ③）
	if !strings.Contains(result.Stdout, "first\n") || !strings.Contains(result.Stdout, "third\n") {
		t.Errorf("全量输出不完整：%q", result.Stdout)
	}
	_ = start
}

// TestRunStreamingSplitsCarriageReturns：`\r` 也是行尾 —— 进度条（`docker pull` / `npm i`）
// 用 `\r` 原地刷新，只认 `\n` 会让它们整段跑完前一行都不吐。`\r\n` 只算**一次**换行。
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
	// 原始字节仍是全量（含那几个 \r）—— 事件流切分不改落盘内容。
	if result.Stdout != "a\rb\rc\r\nd\n" {
		t.Errorf("全量输出被改了：%q", result.Stdout)
	}
}

// TestRunStreamingMergesStdoutAndStderr：OS 级合并 ⇒ 到达顺序就是真实顺序
// （`RunText` 那条路是"先 stdout 再 stderr"，顺序不保证；Python 侧是 `stderr=STDOUT`）。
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

// TestRunStreamingTimeout：超时要**及时**返回 + 回 `ErrTimeout` + 不挂死。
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

// TestRunStreamingSurvivesPanickingOnLine 钉 P2-⑱（v0.56.108）：**订阅者抛错不能打死日志采集**。
//
// 背景：`OnLine` 在生产里接的是 `ctx.Events.EmitLogLine` → `internal/events` 明写
// "订阅者抛错向上传播"（照抄 Python 的 `events.py`）。参考实现那一层包的是
// `suppress(Exception)`（`docs/ops/tool-evidence.md` §5 表第 3 行），Go 侧一直没有对位 ——
// 而这个回调跑在**读线程 goroutine** 里，panic 出去就是**整个进程**（Python 那边只死读线程）。
//
// 判据三条：① 进程不炸、`RunStreaming` 正常返回；② 抛错那一行之后的行照样回调到；
// ③ 全量输出（`Stdout`）不受影响 —— 采集是取证基础设施，订阅者的 bug 不该让它停摆。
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

// TestRunStreamingMatchesRunTextContent：**内容口径**与 `RunText` 的 `stdout+stderr` 对齐
// （流式只改"什么时候能看到"，不改"看到什么"）。两次都真跑。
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

// TestRunStreamingDoesNotWaitForeverForAGrandchild 钉的是 2026-10-24 那次真实挂死
// （六仓库实测，Go/Gin 那一轮 `exec_command` 卡了三十多分钟）。
//
// 现场：`cmd /c start "" "...\Docker Desktop.exe"` —— 直接子进程（`cmd`）**立刻退出**，
// 但它拉起的 GUI 继承了输出管道；读线程永远等不到 EOF，而当时这里在「进程自己退出了」
// 那条路上是**无界**等读线程的 ⇒ `command_timeout` 完全救不了（卡的已经不是 `cmd.Wait()`）。
//
// 判据三条：① 有超时的调用必须在「退出 + 收尾宽限」之后返回（不是等孙进程 6s）；
// ② 要如实标 `DrainCut`（尾巴可能缺，但不能假装收全了）；③ 退出码与已收到的输出照旧算数
// —— 「输出没收全」不是「命令失败」。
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
