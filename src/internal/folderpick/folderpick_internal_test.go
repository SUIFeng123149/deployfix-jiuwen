package folderpick

// 这一层的**内部**单测（要摸 `pickerArgv` 这类未导出助手）。
//
// 为什么单开一个文件：外部测试（`folderpick_test.go`）只能看导出面，而"三个平台各自
// 起哪条命令"是本轮新增的平台判据 —— 它必须有判据（`pickerArgv` 是本包自己的东西，
// 参考实现里对位的是 tkinter，没有可对账的名字）。

import (
	"strings"
	"testing"

	"deployfix/src/internal/proc"
)

// noRun 是内部单测用的"不起进程"注入（这一层测的是 argv 形状，不是真起）。
func noRun([]string, proc.Options) (*proc.Result, error) { return nil, nil }

// TestPlatformPickerArgv：三个平台各自的选择器 argv（**形状**；真机能不能弹出由
// `acceptance/47` 的 WARN 如实说明 —— 本机不一定装了 zenity）。
func TestPlatformPickerArgv(t *testing.T) {
	for _, row := range []struct {
		name  string
		goos  string
		found string
		want  []string
	}{
		{"windows", "windows", "powershell.exe", []string{"powershell.exe", "-NoProfile",
			"-NonInteractive", "-STA", "-Command"}},
		{"darwin", "darwin", "osascript", []string{"osascript", "-e"}},
		{"linux/zenity", "linux", "zenity", []string{"/usr/bin/zenity", "--file-selection",
			"--directory", "--title=选择部署目录", "--filename=D:/初始/"}},
		{"linux/kdialog", "linux", "kdialog", []string{"/usr/bin/kdialog",
			"--getexistingdirectory", "D:/初始"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			deps := Deps{GOOS: row.goos,
				SelfExe: func() string { return "/exe" },
				LookPath: func(name string) (string, bool) {
					return "/usr/bin/" + name, name == row.found
				},
				Run: noRun}
			argv, ok := deps.pickerArgv("D:/初始")
			if !ok {
				t.Fatalf("%s 上找到 %s 时应当给出 argv", row.goos, row.found)
			}
			if len(argv) < len(row.want) {
				t.Fatalf("argv 至少要有 %d 段，实际 %v", len(row.want), argv)
			}
			for index, want := range row.want {
				if argv[index] != want {
					t.Fatalf("argv[%d] 应当是 %q，实际 %v", index, want, argv)
				}
			}
		})
	}
	// 找不到任何一个选择器 → 如实回"没有可用的图形界面"（`Pick` 那条分支的入口）。
	deps := Deps{GOOS: "linux", SelfExe: func() string { return "/exe" },
		LookPath: func(string) (string, bool) { return "", false }, Run: noRun}
	if _, ok := deps.pickerArgv(""); ok {
		t.Error("PATH 上什么都没有时不该给出 argv")
	}
}

// TestPickerArgvWindowsInitialIsQuoted：Windows 那条把初始目录嵌进 PowerShell 脚本里，
// 引号必须被转义（否则带 `'` 的路径会把脚本切碎 —— 那是一条"用户目录名带撇号就崩"的 bug）。
//
// 顺带钉住"脚本里必须真的把结果写到 stdout"（取消 = 什么都不写 ⇒ 调用方看到 `""`）。
func TestPickerArgvWindowsInitialIsQuoted(t *testing.T) {
	deps := Deps{GOOS: "windows", SelfExe: func() string { return "/exe" },
		LookPath: func(string) (string, bool) { return "C:/Windows/powershell.exe", true },
		Run:      noRun}
	argv, ok := deps.pickerArgv(`D:/it's here`)
	if !ok {
		t.Fatal("windows 分支应当给出 argv")
	}
	script := argv[len(argv)-1]
	if !strings.Contains(script, `'D:/it''s here'`) {
		t.Errorf("初始目录的单引号必须被翻倍转义：%s", script)
	}
	if !strings.Contains(script, `[Console]::Out.Write($d.SelectedPath)`) {
		t.Errorf("脚本必须把选中的路径写到 stdout（取消就什么都不写）：%s", script)
	}
}

// TestZenityInitialGetsTrailingSeparator：zenity 把"以 `/` 结尾的路径"当**起始目录**
// （不补的话它会把最后一段当成要预选的文件名）。
func TestZenityInitialGetsTrailingSeparator(t *testing.T) {
	if got := withTrailingSeparator("D:/初始"); got != "D:/初始/" {
		t.Errorf("应当补 `/`，实际 %q", got)
	}
	if got := withTrailingSeparator("D:/初始/"); got != "D:/初始/" {
		t.Errorf("已经有了就不该重复补，实际 %q", got)
	}
}
