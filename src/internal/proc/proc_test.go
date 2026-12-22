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

// 金标覆盖"参考实现观测到的行为"；这里补的是**边界与不变量**（金标用例之外的保证）。

func TestDecodeOutputNeverPanics(t *testing.T) {
	samples := [][]byte{
		nil, {}, {0x00}, {0xff}, {0xfe, 0xff}, {0xd3, 0xff, 0xfe, 0x00, 0x67},
		[]byte(strings.Repeat("中文", 100)),
		[]byte{0x80, 0x81, 0x82, 0x83},
	}
	for _, raw := range samples {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("DecodeOutput(%v) panic 了：%v", raw, r)
				}
			}()
			_ = proc.DecodeOutput(raw)
		}()
	}
}

func TestDecodeOutputReplaceGranularityIsPerByte(t *testing.T) {
	// Python 的 errors="replace" 是**每个非法字节**一个 U+FFFD；Go 的 strings.ToValidUTF8 是每段一个。
	// 这里钉住我们的实现是"逐字节"（否则两侧文本会差出替换字符个数）。
	got := proc.DecodeOutput([]byte{0xd3, 0xff, 0xfe})
	if want := "\ufffd\ufffd\ufffd"; got != want {
		t.Errorf("逐字节替换被破坏：got %q want %q", got, want)
	}
}

func TestDecodeOutputKeepsLatin1Doppelganger(t *testing.T) {
	// e9 e8 是合法 GBK（殍）—— 所以 UTF-8 失败后应当**被 GBK 接住**，而不是走替换。
	if got := proc.DecodeOutput([]byte{0xe9, 0xe8}); got != "殍" {
		t.Errorf("got %q，期望 GBK 解出的 殍", got)
	}
}

func TestCreateNoWindowValue(t *testing.T) {
	if proc.CreateNoWindow != 0x08000000 {
		t.Fatalf("CREATE_NO_WINDOW 的值写错了：%#x", proc.CreateNoWindow)
	}
}

func TestRunTextSimpleAndOutput(t *testing.T) {
	res, err := proc.RunTextSimple("python3", "-c", "print('hello 中文')")
	if err != nil {
		t.Fatal(err)
	}
	if res.ReturnCode != 0 || res.Stdout != "hello 中文\n" || res.Stderr != "" {
		t.Fatalf("结果不对：rc=%d stdout=%q stderr=%q", res.ReturnCode, res.Stdout, res.Stderr)
	}
	text, err := proc.Output("python3", "-c", "print('x')")
	if err != nil || text != "x\n" {
		t.Fatalf("Output: %q %v", text, err)
	}
}

func TestRunTextMissingBinaryIsError(t *testing.T) {
	res, err := proc.RunText([]string{"df-no-such-binary-xyz"}, proc.Options{})
	if err == nil {
		t.Fatalf("起不来的命令必须报错（拿到 res=%+v）", res)
	}
	var checkErr *proc.CheckError
	if errors.As(err, &checkErr) {
		t.Fatal("ENOENT 不该被当成 CheckError")
	}
}

func TestRunTextTimeoutKillsChild(t *testing.T) {
	start := time.Now()
	res, err := proc.RunText([]string{"python3", "-c", "import time; time.sleep(10)"},
		proc.Options{Timeout: 300 * time.Millisecond})
	elapsed := time.Since(start)
	if !errors.Is(err, proc.ErrTimeout) {
		t.Fatalf("期望超时，拿到 %v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("超时没生效（耗时 %v）", elapsed)
	}
	_ = res
}

// TestRunTextTimeoutIsBoundedWhenGrandchildHoldsPipe 钉的是 go-lessons #281 那条：
// **kill 一个进程 ≠ 它的子孙都死**。RunText 把子进程输出接到 bytes.Buffer 上，
// `cmd.Wait()` 要等**所有**写端关闭才回来 —— 而 kill 掉的只是直接子进程。
//
// 样例为什么必须这么写：`sh -c "sleep 30"` 在多数 shell 里会被优化成 exec（没有孙进程），
// 照不出问题；`sh -c "sleep 10; echo done"` 会 fork 出 sleep —— kill 掉 sh 之后，
// sleep 仍攥着同一个管道写端。真机现场（se12c916940）是同一形状：`docker.exe` + 插件
// `docker-compose.exe` ⇒ 300s 的 compose up 到 **878s** 才回来。
func TestRunTextTimeoutIsBoundedWhenGrandchildHoldsPipe(t *testing.T) {
	if proc.NativeWindows {
		t.Skip("这条用 POSIX shell 造孙进程")
	}
	begin := time.Now()
	_, err := proc.RunText([]string{"/bin/sh", "-c", "sleep 10; echo done"},
		proc.Options{Timeout: 300 * time.Millisecond})
	elapsed := time.Since(begin)
	if !errors.Is(err, proc.ErrTimeout) {
		t.Fatalf("期望 ErrTimeout，实际 %v（耗时 %v）", err, elapsed)
	}
	// 300ms 超时 + 1s 收尾宽限：留足余量也只该在 5s 内回来。
	if elapsed > 5*time.Second {
		t.Fatalf("超时后 %v 才回来 —— 收尾无界：kill 掉的是直接子进程，孙进程还攥着管道写端", elapsed)
	}
}

// TestRunTextSuccessPathToleratesOrphanWriters：直接子进程**自己**正常退出了，
// 但后台还留着写管道的孙进程 —— 有界收尾不该把它变成"失败"（退出码仍是 0，
// 调用方不该因为一句迟到的日志而把一次成功的部署判成异常）。
func TestRunTextSuccessPathToleratesOrphanWriters(t *testing.T) {
	if proc.NativeWindows {
		t.Skip("这条用 POSIX shell 造孙进程")
	}
	begin := time.Now()
	res, err := proc.RunText([]string{"/bin/sh", "-c", "(sleep 10; echo late) & echo now"},
		proc.Options{Timeout: 30 * time.Second})
	elapsed := time.Since(begin)
	if err != nil {
		t.Fatalf("子进程退出码 0，不该因为孙进程攥着管道而报错：%v", err)
	}
	if res.ReturnCode != 0 || !strings.Contains(res.Stdout, "now") {
		t.Fatalf("结果不对：rc=%d stdout=%q", res.ReturnCode, res.Stdout)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("子进程早就退出了，却等了 %v —— 收尾无界（被孙进程的写端拖住）", elapsed)
	}
}

func TestRunTextLargeOutputIsNotTruncated(t *testing.T) {
	code := "import sys\nfor i in range(5000):\n    sys.stdout.write('line-%d\\n' % i)\n"
	res, err := proc.RunText([]string{"python3", "-c", code}, proc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(res.Stdout, "\n"), "\n")
	if len(lines) != 5000 || lines[0] != "line-0" || lines[4999] != "line-4999" {
		t.Fatalf("输出被截断或错位：%d 行，首 %q 尾 %q", len(lines), lines[0], lines[len(lines)-1])
	}
}

func TestRunTextCwdAndEnv(t *testing.T) {
	dir := t.TempDir()
	res, err := proc.RunText([]string{"python3", "-c", "import os; print(os.getcwd())"},
		proc.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimRight(res.Stdout, "\n"); got != dir && filepath.Base(got) != filepath.Base(dir) {
		t.Fatalf("cwd 没生效：%q（期望 %q）", got, dir)
	}

	res, err = proc.RunText([]string{"python3", "-c", "import os; print(os.environ.get('DF_X', 'MISSING'))"},
		proc.Options{Env: proc.EnvironWith(map[string]string{"DF_X": "42"})})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(res.Stdout) != "42" {
		t.Fatalf("env 覆盖没生效：%q", res.Stdout)
	}
	// EnvironWith 必须**替换**而不是追加同名键（否则子进程读到哪个取决于顺序）
	env := proc.EnvironWith(map[string]string{"PATH": "/df-probe-path"})
	count := 0
	for _, item := range env {
		if strings.HasPrefix(item, "PATH=") {
			count++
			if item != "PATH=/df-probe-path" {
				t.Fatalf("PATH 没被替换：%q", item)
			}
		}
	}
	if count != 1 {
		t.Fatalf("环境里 PATH 出现 %d 次（应当只有 1 次）", count)
	}
}

func TestRunTextShowWindowFlagDoesNotBreakOnThisPlatform(t *testing.T) {
	// Linux 上 show_window=true 也要能跑（不能去设 creationflags —— 那会直接报错）。
	if proc.NativeWindows {
		t.Skip("只在非原生 Windows 上验证这个分支")
	}
	if _, err := proc.RunText([]string{"python3", "-c", "print('ok')"}, proc.Options{ShowWindow: true}); err != nil {
		t.Fatalf("ShowWindow 分支在非 Windows 上报错了：%v", err)
	}
	_ = os.Getpid
}
