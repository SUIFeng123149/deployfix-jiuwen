package shellenv_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/shellenv"
)

// 不变量（金标之外的那一半）：金标钉的是"和参考实现一样"，这里钉"这一层自己的纪律"——
// 尤其是最危险的那条：**跑不了就如实说**（绝不能返回空 argv 却不给原因）。

func TestPowershellArgvCarriesExitTailAndUtf8(t *testing.T) {
	which := func(name string) string {
		if name == "pwsh" {
			return "/usr/bin/pwsh"
		}
		return ""
	}
	argv := shellenv.ShellArgv("echo hi", "linux", "powershell", which)
	// [exe, -NoProfile, -NonInteractive, -ExecutionPolicy, Bypass, -Command, <前缀+命令+尾巴>]
	if len(argv) != 7 {
		t.Fatalf("PowerShell argv 形状变了：%q", argv)
	}
	command := argv[6]
	if !strings.HasPrefix(command, shellenv.PSUtf8Prefix) {
		t.Errorf("命令前必须挂 UTF-8 前缀（否则中文输出乱码）：%q", command)
	}
	if !strings.HasSuffix(command, shellenv.PSExitTail) {
		t.Errorf("命令尾必须挂退出码透传（否则失败了也报成功）：%q", command)
	}
	if !strings.Contains(shellenv.PSExitTail, "exit $LASTEXITCODE") {
		t.Errorf("退出码尾巴的内容变了：%q", shellenv.PSExitTail)
	}
}

// 真实故障回归：Windows 上 `dir C:\PROGRA~1\...` 的反斜杠不能被当成转义吃掉。
func TestWindowsSplitKeepsBackslashes(t *testing.T) {
	tokens, err := shellenv.SplitCommandLine(`dir C:\PROGRA~1\Java\jdk-21\bin`, "win32")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	joined := strings.Join(tokens, "|")
	if joined != `dir|C:\PROGRA~1\Java\jdk-21\bin` {
		t.Fatalf("反斜杠被吃掉了（v0.56.47 真机故障）：%q", tokens)
	}
}

// `cmd /c <整串>` 里的绝对路径 exe 要去掉多余包装；操作符要**拒绝并给替代方案**（不静默执行）。
func TestPlanCommandDropsWrapperAndRejectsOperators(t *testing.T) {
	exists := func(path string) bool { return path == `C:\tools\run.exe` }
	plan, err := shellenv.PlanCommand([]string{"cmd", "/c", `C:\tools\run.exe --fast`}, "win32", exists)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(plan.Argv) != 2 || plan.Argv[0] != `C:\tools\run.exe` {
		t.Fatalf("没有去掉 cmd 包装：%q", plan.Argv)
	}
	if plan.Note == "" || !plan.OK() {
		t.Fatalf("改写过就要有 note，且 ok 为真：%+v", plan)
	}

	rejected, err := shellenv.PlanCommand([]string{"cmd", "/c", "mvn package && echo done"}, "win32", exists)
	if err != nil {
		t.Fatalf("不该报错（这里是 problem，不是 error）：%v", err)
	}
	if rejected.OK() || rejected.Problem == "" {
		t.Fatalf("含操作符必须被拒绝：%+v", rejected)
	}
	for _, want := range []string{"不经过 shell", "拆成多次 exec_command", ".cmd/.bat"} {
		if !strings.Contains(rejected.Problem, want) {
			t.Errorf("拒绝话术缺少可行替代（%q）：%s", want, rejected.Problem)
		}
	}
}

func TestPlanCommandResolvesGitShForDeploymentScript(t *testing.T) {
	sh := `C:\Program Files\Git\usr\bin\sh.exe`
	t.Setenv("ProgramFiles", `C:\Program Files`)
	plan, err := shellenv.PlanCommand([]string{"sh", "deploy.sh"}, "win32",
		func(path string) bool { return path == sh })
	if err != nil {
		t.Fatal(err)
	}
	if !plan.OK() || len(plan.Argv) != 2 || plan.Argv[0] != sh {
		t.Fatalf("Git sh was not resolved: %+v", plan)
	}
}

func TestPlanCommandKeepsExplicitGitBinSh(t *testing.T) {
	sh := `C:\Program Files\Git\bin\sh.exe`
	for _, args := range [][]string{
		{sh, "./deploy.sh"},
		{`"` + sh + `"`, "./deploy.sh"},
	} {
		plan, err := shellenv.PlanCommand(args, "win32", func(path string) bool {
			return path == sh
		})
		if err != nil {
			t.Fatal(err)
		}
		if !plan.OK() || len(plan.Argv) != 2 ||
			strings.Trim(plan.Argv[0], `"'`) != sh ||
			plan.Argv[1] != "./deploy.sh" {
			t.Fatalf("explicit Git bin sh must stay executable: %+v", plan)
		}
	}
}

// 纪律：跑不了 → 必须给 reason；能跑 → 必须有 tool 与 argv。
func TestScriptPlanNeverFailsSilently(t *testing.T) {
	noTools := func(string) string { return "" }
	posix := func(name string) string {
		switch name {
		case "sh":
			return "/bin/sh"
		case "bash":
			return "/bin/bash"
		}
		return ""
	}
	cases := []struct {
		path     string
		which    shellenv.Which
		platform string
	}{
		{"/x/deploy.sh", noTools, "linux"},
		{"/x/deploy.sh", posix, "linux"},
		{"/x/deploy.cmd", posix, "linux"},
		{"/x/deploy.ps1", noTools, "win32"},
		{"/x/notes.txt", posix, "linux"},
		{"/x/run", posix, "linux"},
	}
	for _, c := range cases {
		plan := shellenv.ScriptArgv(c.path, c.platform, c.which)
		if plan.OK() {
			if len(plan.Argv) < 2 || plan.Tool == "" || plan.Kind == "" {
				t.Errorf("%s：能跑却没给出 argv/tool/kind：%+v", c.path, plan)
			}
			if plan.Reason != "" {
				t.Errorf("%s：能跑就不该有 reason：%q", c.path, plan.Reason)
			}
			continue
		}
		if plan.Reason == "" {
			t.Errorf("%s：跑不了却没说原因（最危险的情况）：%+v", c.path, plan)
		}
		if len(plan.Argv) != 0 {
			t.Errorf("%s：跑不了却留了 argv：%+v", c.path, plan)
		}
	}
}

// interop 露出来的 Windows 工具不能被当成 POSIX 工具（netstat/v0.28.0 那一类错误）。
func TestInteropBinariesAreNotPosixTools(t *testing.T) {
	interop := func(name string) string {
		switch name {
		case "sh":
			return "/usr/bin/sh"
		case "cmd":
			return "/mnt/c/Windows/system32/cmd.exe"
		case "powershell":
			return "C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe"
		}
		return ""
	}
	if got := shellenv.Describe(interop, "linux"); got["cmd"] != "" || got["powershell"] != "" {
		t.Errorf("Linux 上不该把 interop 的 cmd/powershell 报成可用：%+v", got)
	}
	if shellenv.ShellKind("linux", interop) != "posix" {
		t.Error("Linux 的 shell_kind 永远是 posix")
	}
	if got := shellenv.PowershellExe(interop, "linux"); got != "" {
		t.Errorf("POSIX 上不该认 interop 的 powershell.exe：%q", got)
	}
}

// 默认脚本名：平台自己的排前面（否则会先撞上"跑不了的那个"，报一个看不懂的错）。
func TestDefaultScriptNamesPreferOwnPlatform(t *testing.T) {
	linux := shellenv.DefaultScriptNames("linux")
	windows := shellenv.DefaultScriptNames("win32")
	if !strings.HasSuffix(linux[0], ".sh") {
		t.Errorf("Linux 的第一个候选该是 .sh：%v", linux[:3])
	}
	if !strings.HasSuffix(windows[0], ".ps1") {
		t.Errorf("Windows 的第一个候选该是 .ps1：%v", windows[:3])
	}
	if len(linux) != len(windows) {
		t.Errorf("两个平台应覆盖同一批候选：%d vs %d", len(linux), len(windows))
	}
}

// 8.3 短路径被转义吃掉后的畸形 token 必须被认出来（真机实录，且曾被后台执行）。
func TestFirstMangledPathCatchesRealRecord(t *testing.T) {
	mangled := shellenv.FirstMangledPath([]string{"cmd", "/c", "C:PROGRA~1Javajdk-21binjava.exe", "-version"})
	if mangled != "C:PROGRA~1Javajdk-21binjava.exe" {
		t.Fatalf("没认出畸形路径：%q", mangled)
	}
	// 正常的盘符相对路径不该误报
	if got := shellenv.FirstMangledPath([]string{"C:temp", "x"}); got != "" {
		t.Fatalf("误报了正常路径：%q", got)
	}
}

// 未加引号的带空格路径：只在"拼出来真的是个文件"时才还原，绝不猜。
func TestMergeExistingPathOnlyWhenFileExists(t *testing.T) {
	tokens := []string{`C:\Program Files\MySQL\bin\mysql.exe`, "-uroot"}
	exists := func(path string) bool { return path == `C:\Program Files\MySQL\bin\mysql.exe` }
	merged := shellenv.MergeExistingPath(tokens, exists)
	if len(merged) != 2 || merged[0] != `C:\Program Files\MySQL\bin\mysql.exe` {
		t.Fatalf("没把带空格路径拼回来：%q", merged)
	}
	if got := shellenv.MergeExistingPath(tokens, func(string) bool { return false }); len(got) != 2 {
		t.Fatalf("文件不存在时不该动：%q", got)
	}
}
