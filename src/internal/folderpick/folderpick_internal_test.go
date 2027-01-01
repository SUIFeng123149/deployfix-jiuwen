package folderpick

import (
	"strings"
	"testing"

	"deployfix/src/internal/proc"
)

// noRun 是内部单测用的"不起进程"注入（这一层测的是 argv 形状，不是真起）。
func noRun([]string, proc.Options) (*proc.Result, error) { return nil, nil }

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
	deps := Deps{GOOS: "linux", SelfExe: func() string { return "/exe" },
		LookPath: func(string) (string, bool) { return "", false }, Run: noRun}
	if _, ok := deps.pickerArgv(""); ok {
		t.Error("PATH 上什么都没有时不该给出 argv")
	}
}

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

func TestZenityInitialGetsTrailingSeparator(t *testing.T) {
	if got := withTrailingSeparator("D:/初始"); got != "D:/初始/" {
		t.Errorf("应当补 `/`，实际 %q", got)
	}
	if got := withTrailingSeparator("D:/初始/"); got != "D:/初始/" {
		t.Errorf("已经有了就不该重复补，实际 %q", got)
	}
}
