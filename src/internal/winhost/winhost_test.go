package winhost_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/winhost"
)

// 不变量（金标之外那一半）：金标钉"与参考实现一样"，这里钉**安全边界**——
// 尤其是"绝不用 Linux 的同名程序冒充 Windows 工具"（v0.22.0 真机教训）。

func TestInteropOnlyAcceptsExeSuffix(t *testing.T) {
	// WSL interop + 同时有 Linux 的 netstat：**只能用 .exe**，否则会解析 Linux 输出（状态词 LISTEN）
	deps := winhost.Deps{
		NativeWindows: boolPtr(false),
		ReadFile:      func(string) ([]byte, error) { return []byte("microsoft wsl2"), nil },
		Which: func(name string) string {
			switch name {
			case "netstat":
				return "/usr/bin/netstat"
			case "netstat.exe":
				return "/mnt/c/Windows/System32/NETSTAT.EXE"
			}
			return ""
		},
	}
	if got := winhost.WindowsExe(deps, "netstat"); got != "/mnt/c/Windows/System32/NETSTAT.EXE" {
		t.Fatalf("interop 下必须走 .exe：%q", got)
	}
	if got := winhost.WhichTool(deps, "netstat"); got != "/mnt/c/Windows/System32/NETSTAT.EXE" {
		t.Fatalf("which_tool 也不能拿 Linux 的凑数：%q", got)
	}
	// 名单外的工具名不猜
	if got := winhost.WindowsExe(deps, "explorer"); got != "" {
		t.Fatalf("名单外的名字应返回空：%q", got)
	}
}

func TestNativeWindowsPrefersBareName(t *testing.T) {
	deps := winhost.Deps{
		NativeWindows: boolPtr(true),
		ReadFile:      func(string) ([]byte, error) { return nil, os.ErrNotExist },
		Which: func(name string) string {
			if name == "tasklist" {
				return `C:\Windows\System32\tasklist.exe`
			}
			return ""
		},
	}
	if got := winhost.WindowsExe(deps, "tasklist"); got != `C:\Windows\System32\tasklist.exe` {
		t.Fatalf("原生 Windows 应优先裸名：%q", got)
	}
	// 没有 tasklist.exe 时兜底到 .exe（这里 which("tasklist.exe") 也返回空 → 空）
	if got := winhost.WindowsExe(deps, "netstat"); got != "" {
		t.Fatalf("找不到就该是空：%q", got)
	}
}

func TestParseNetstatRejectsLinuxOutput(t *testing.T) {
	// Linux netstat 的状态词是 LISTEN（不是 LISTENING）→ 一行都不该解析出来
	linuxSample := "Proto Recv-Q Send-Q Local Address           State       PID/Program name\n" +
		"tcp        0      0 127.0.0.1:631           0.0.0.0:*               LISTEN      -\n"
	if rows := winhost.ParseNetstatAno(linuxSample); len(rows) != 0 {
		t.Fatalf("Linux 输出不该解析出监听行：%+v", rows)
	}
	// Windows 的 IPv6 行 `[::]:135` 也要能读出端口
	windows := "  TCP    [::]:135               [::]:0                 LISTENING       2064\n"
	rows := winhost.ParseNetstatAno(windows)
	if len(rows) != 1 || rows[0].Port != 135 || rows[0].PID != 2064 || rows[0].Proto != "TCP" {
		t.Fatalf("IPv6 行解析不对：%+v", rows)
	}
}

func TestIntOrNoneGoesThroughString(t *testing.T) {
	// Python 是 `int(str(value))`：先转字符串再解析 —— 3.0 会 ValueError，不该被"顺手兜底"
	if _, ok := winhost.IntOrNone("3.0"); ok {
		t.Fatal("int(str(3.0)) 在 Python 里是 ValueError → 这里必须 false")
	}
	if value, ok := winhost.IntOrNone(" 42 "); !ok || value != 42 {
		t.Fatalf("int(' 42 ') 应得 42：%v %v", value, ok)
	}
	if _, ok := winhost.IntOrNone(nil); ok {
		t.Fatal("None 应 false")
	}
}

func TestCrlfFixesOnlyScriptSuffixes(t *testing.T) {
	home := t.TempDir()
	files := map[string]string{
		"run.cmd":    "a\nb\n",
		"deploy.bat": "x\r\n",
		"boot.ps1":   "Write-Host 'x'\n",
		"run.sh":     "#!/bin/sh\r\necho hi\r\n",
		"notes.txt":  "a\r\n",
	}
	paths := []string{}
	for name, content := range files {
		path := filepath.Join(home, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("写失败：%v", err)
		}
		paths = append(paths, path)
	}
	messages := []string{}
	fixed := winhost.EnableCRLFSafeScripts(winhost.System(), paths, func(m string) { messages = append(messages, m) })
	// 该修的是**换行不一致**的那些：脚本后缀要 CRLF（run.cmd / boot.ps1）、其余要 LF
	// （run.sh 与 notes.txt 都是 CRLF → 也修）；`deploy.bat` 本来就是 CRLF → 不动。
	if len(fixed) != 4 {
		t.Fatalf("该修 4 个文件，实际 %d：%v", len(fixed), fixed)
	}
	if len(messages) != 1 || !strings.Contains(messages[0], "已按平台修正换行") {
		t.Fatalf("应有一条汇总提示：%v", messages)
	}
	cmd, _ := os.ReadFile(filepath.Join(home, "run.cmd"))
	if string(cmd) != "a\r\nb\r\n" {
		t.Fatalf(".cmd 应转成 CRLF：%q", cmd)
	}
	sh, _ := os.ReadFile(filepath.Join(home, "run.sh"))
	if string(sh) != "#!/bin/sh\necho hi\n" {
		t.Fatalf(".sh 应转成 LF：%q", sh)
	}
	txt, _ := os.ReadFile(filepath.Join(home, "notes.txt"))
	if string(txt) != "a\n" {
		t.Fatalf("非脚本后缀按 LF 归一化（Python 侧就是这样）：%q", txt)
	}
}

// `System()` 至少要在本机可用（真找工具、真起进程都由它兜底）。
func TestSystemDepsSmoke(t *testing.T) {
	deps := winhost.System()
	if deps.Which == nil || deps.RunText == nil || deps.ReadFile == nil {
		t.Fatal("System() 的注入点不该为空")
	}
	if got := deps.Which("sh"); got == "" {
		t.Fatal("本机应该找得到 sh")
	}
	code, output := deps.RunText([]string{"sh", "-c", "echo hi"}, 5*time.Second)
	if code != 0 || !strings.Contains(output, "hi") {
		t.Fatalf("真起进程失败：rc=%d out=%q", code, output)
	}
}

func boolPtr(value bool) *bool { return &value }
