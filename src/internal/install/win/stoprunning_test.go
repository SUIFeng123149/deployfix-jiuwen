package win_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/install"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
)

// runCall 记一次子进程调用，供断言"起的是谁、带的什么参数"。
type runCall struct {
	Argv []string
}

// stopFakeDeps 造一份只有"列进程 / 杀进程"需要的注入面的 Deps：
// `Which` 给一条 PowerShell、`Run` 按顺序回打好的脚本结果。
func stopFakeDeps(t *testing.T, answers []runResult) (win.Deps, *[]runCall) {
	t.Helper()
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	calls := &[]runCall{}
	index := 0
	deps.Which = func(name string) string {
		if name == "powershell.exe" {
			return `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
		}
		return ""
	}
	deps.Environ = func(string) string { return `C:\Windows` }
	deps.Run = func(argv []string, _ win.RunOptions) (*win.RunResult, error) {
		*calls = append(*calls, runCall{Argv: argv})
		if index >= len(answers) {
			index++
			return &win.RunResult{Code: 0}, nil
		}
		answer := answers[index]
		index++
		return answer.Result, answer.Err
	}
	return deps, calls
}

type runResult struct {
	Result *win.RunResult
	Err    error
}

func TestRunningUnderOnlyCountsProcessesBelowTheRoot(t *testing.T) {
	deps, calls := stopFakeDeps(t, []runResult{{Result: &win.RunResult{
		Code: 0,
		Stdout: "4321\tD:\\DeployFix\\app\\DeployFix\\DeployFix.exe\n" +
			"777\tD:\\DeployFixX\\app\\DeployFix\\DeployFix.exe\n" +
			"\n" +
			"not-a-row\n",
	}}})

	running, err := win.RunningUnder(deps, `D:\DeployFix\`)
	if err != nil {
		t.Fatalf("列进程失败：%v", err)
	}
	if len(running) != 2 {
		t.Fatalf("解析出的行数不对：%v", running)
	}
	if running[0].PID != 4321 || running[1].PID != 777 {
		t.Errorf("pid 解析不对：%v", running)
	}
	if !strings.HasSuffix(running[0].Path, `DeployFix.exe`) {
		t.Errorf("路径解析不对：%q", running[0].Path)
	}
	argv := (*calls)[0].Argv
	script := argv[len(argv)-1]
	if strings.Contains(script, `$root='D:\DeployFix\'`) {
		t.Errorf("前缀没去掉尾部分隔符 —— 会把兄弟目录的进程算成自己的：%s", script)
	}
	if !strings.Contains(script, `StartsWith($root.ToLowerInvariant())`) {
		t.Errorf("没按可执行文件路径前缀判归属：%s", script)
	}
	if !strings.Contains(script, "Name='DeployFix.exe'") {
		t.Errorf("镜像名不是同一份口径：%s", script)
	}
}

func TestRunningUnderIsLoudWhenItCannotTell(t *testing.T) {
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	deps.Which = func(string) string { return "" }
	deps.FS = emptyFS{}
	deps.OSName = func() string { return "posix" }
	deps.Run = func([]string, win.RunOptions) (*win.RunResult, error) {
		t.Fatal("拿不到 PowerShell 时**一个进程都不该起**")
		return nil, nil
	}
	if _, err := win.RunningUnder(deps, `D:\DeployFix`); err == nil ||
		!strings.Contains(err.Error(), "PowerShell") {
		t.Errorf("拿不到 PowerShell 必须响亮回错：%v", err)
	} else if !errors.Is(err, win.ErrCannotTell) {
		t.Errorf("「说不清」要能被调用方认出来（ErrCannotTell），否则只能对用户说「检测到在运行」：%v", err)
	}
	// 空根同理（没有根就没法判归属）。
	if _, err := win.RunningUnder(deps, "  "); !errors.Is(err, win.ErrRootEmpty) {
		t.Errorf("空安装根应当回 ErrRootEmpty：%v", err)
	}
	// 命令本身失败也要冒泡（不是"0 个进程"）。
	bad, _ := stopFakeDeps(t, []runResult{{Result: &win.RunResult{Code: 1, Stderr: "拒绝访问"}}})
	if _, err := win.RunningUnder(bad, `D:\DeployFix`); err == nil ||
		!strings.Contains(err.Error(), "拒绝访问") {
		t.Errorf("列进程失败必须冒泡原话：%v", err)
	}
}

func TestStopRunningClientKillsOnlyItsOwnAndVerifies(t *testing.T) {
	deps, calls := stopFakeDeps(t, []runResult{
		{Result: &win.RunResult{Code: 0, Stdout: "4321\tD:\\DeployFix\\app\\DeployFix\\DeployFix.exe\n" +
			"555\tD:\\DeployFix\\app\\DeployFix\\DeployFix.exe\n"}},
		{Result: &win.RunResult{Code: 0}}, // taskkill #1
		{Result: &win.RunResult{Code: 0}}, // taskkill #2
		{Result: &win.RunResult{Code: 0}}, // 复核：没了
	})
	stopped, err := win.StopRunningClient(deps, `D:\DeployFix`)
	if err != nil {
		t.Fatalf("停进程失败：%v", err)
	}
	if len(stopped) != 2 {
		t.Errorf("应当报出停掉的两个：%v", stopped)
	}
	if len(*calls) != 4 {
		t.Fatalf("子进程调用次数不对（列 / 杀 / 杀 / 复核）：%d", len(*calls))
	}
	for _, index := range []int{1, 2} {
		argv := (*calls)[index].Argv
		joined := strings.Join(argv, " ")
		if !strings.Contains(joined, "taskkill") || !strings.Contains(joined, "/PID") ||
			!strings.Contains(joined, "/T") || !strings.Contains(joined, "/F") {
			t.Errorf("第 %d 次调用不是 taskkill /T /F：%v", index, argv)
		}
	}
	if !strings.Contains(strings.Join((*calls)[1].Argv, " "), "4321") ||
		!strings.Contains(strings.Join((*calls)[2].Argv, " "), "555") {
		t.Errorf("杀的不是列出来的那两个 pid：%v / %v", (*calls)[1].Argv, (*calls)[2].Argv)
	}

	quiet, quietCalls := stopFakeDeps(t, []runResult{{Result: &win.RunResult{Code: 0}}})
	stopped, err = win.StopRunningClient(quiet, `D:\DeployFix`)
	if err != nil || len(stopped) != 0 {
		t.Errorf("没在跑时应当 (空, nil)：%v %v", stopped, err)
	}
	if len(*quietCalls) != 1 {
		t.Errorf("没在跑时只该列一次：%d", len(*quietCalls))
	}

	stubborn, _ := stopFakeDeps(t, []runResult{
		{Result: &win.RunResult{Code: 0, Stdout: "4321\tD:\\DeployFix\\app\\DeployFix\\DeployFix.exe\n"}},
		{Result: &win.RunResult{Code: 0}},
		{Result: &win.RunResult{Code: 0, Stdout: "4321\tD:\\DeployFix\\app\\DeployFix\\DeployFix.exe\n"}},
	})
	if _, err := win.StopRunningClient(stubborn, `D:\DeployFix`); err == nil ||
		!strings.Contains(err.Error(), "还有 1 个妙手进程在跑") {
		t.Errorf("停不掉必须响亮回错（调用方据此不删任何文件）：%v", err)
	}
}

func TestPerformInstallStopsRunningBeforeAnyDeletion(t *testing.T) {
	order := []string{}
	fake := func(root string) ([]string, error) {
		order = append(order, "stop:"+root)
		return []string{"pid=4321"}, nil
	}
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	deps.ClientInstall = func(string, install.ClientInstallOptions) (*install.ClientInstallResult, error) {
		order = append(order, "install")
		return &install.ClientInstallResult{Root: `D:\DeployFix`}, nil
	}
	deps.ClientStatus = func(string) *pyjson.Object {
		return pyjson.NewObjectFrom(pyjson.F("installed", true), pyjson.F("version", "0.0.0"))
	}
	said := []string{}
	if _, err := win.PerformInstall(deps, "payload.zip", win.PerformInstallOptions{
		Root: `D:\DeployFix`, Say: func(text string) { said = append(said, text) },
		StopRunning: fake,
	}); err != nil {
		t.Fatalf("安装失败：%v", err)
	}
	if len(order) < 2 || order[0] != `stop:D:\DeployFix` || order[1] != "install" {
		t.Errorf("次序不对（必须**先停后装**）：%v", order)
	}
	if joined := strings.Join(said, "|"); !strings.Contains(joined, "安装前先停掉它：pid=4321") {
		t.Errorf("停了谁必须如实进日志：%q", joined)
	}

	installed := false
	broken := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	broken.ClientInstall = func(string, install.ClientInstallOptions) (*install.ClientInstallResult, error) {
		installed = true
		return &install.ClientInstallResult{}, nil
	}
	_, err := win.PerformInstall(broken, "payload.zip", win.PerformInstallOptions{
		Root: `D:\DeployFix`, Say: func(string) {},
		StopRunning: func(string) ([]string, error) { return nil, errors.New("还有 1 个妙手进程在跑") },
	})
	if err == nil {
		t.Fatal("停不掉时必须失败（否则下一步就是把旧安装删残）")
	}
	if installed {
		t.Error("停不掉却已经调了 ClientInstall —— 旧安装会被删掉一半")
	}
	if !strings.Contains(err.Error(), "一个文件都没删") {
		t.Errorf("失败话术要说清「一个文件都没删」：%v", err)
	}

	if _, err := win.PerformInstall(deps, "payload.zip", win.PerformInstallOptions{
		Root: `D:\DeployFix`, Say: func(string) {},
	}); err != nil {
		t.Fatalf("空缝时安装不该失败：%v", err)
	}
}

// ── 2026-10-21 现场的两条判据（另一台电脑上"找不到 PowerShell" + 安装根是 posix 形态）──

func TestRunningUnderNormalizesPosixShapedRoot(t *testing.T) {
	deps, calls := stopFakeDeps(t, []runResult{{Result: &win.RunResult{Code: 0}}})
	if _, err := win.RunningUnder(deps, "D:/DeployFix/"); err != nil {
		t.Fatalf("列进程失败：%v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("应当只起一次枚举：%d", len(*calls))
	}
	argv := (*calls)[0].Argv
	script := argv[len(argv)-1]
	if !strings.Contains(script, `$root='D:\DeployFix'`) {
		t.Errorf("posix 形态的安装根没被统一成反斜杠形态 —— 真机上会一个都匹配不上：%s", script)
	}
	if strings.Contains(script, "D:/DeployFix") {
		t.Errorf("脚本里还留着正斜杠形态的根：%s", script)
	}
}

func TestRunningUnderFallsBackToWellKnownPowerShell(t *testing.T) {
	wellKnown := `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	deps.Which = func(string) string { return "" }
	deps.OSName = func() string { return "posix" }
	deps.FS = filesFS{files: map[string]bool{wellKnown: true}}
	deps.Environ = func(name string) string {
		if name == "SystemRoot" {
			return `C:\Windows`
		}
		return ""
	}
	var started []string
	deps.Run = func(argv []string, _ win.RunOptions) (*win.RunResult, error) {
		started = argv
		return &win.RunResult{Code: 0}, nil
	}
	if _, err := win.RunningUnder(deps, `D:\DeployFix`); err != nil {
		t.Fatalf("固定落点上有 PowerShell 却仍然回错：%v", err)
	}
	if len(started) == 0 || started[0] != wellKnown {
		t.Errorf("起的不是固定落点那份 PowerShell：%v", started)
	}
}

func TestPerformInstallSaysCannotTellHonestly(t *testing.T) {
	installed := false
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	deps.ClientInstall = func(string, install.ClientInstallOptions) (*install.ClientInstallResult, error) {
		installed = true
		return &install.ClientInstallResult{}, nil
	}
	_, err := win.PerformInstall(deps, "payload.zip", win.PerformInstallOptions{
		Root: `D:\DeployFix`, Say: func(string) {},
		StopRunning: func(string) ([]string, error) {
			return nil, fmt.Errorf("%w：找不到 PowerShell", win.ErrCannotTell)
		},
	})
	if err == nil {
		t.Fatal("说不清时必须失败（否则下一步就是把旧安装删残）")
	}
	if installed {
		t.Error("说不清却已经调了 ClientInstall")
	}
	if !strings.Contains(err.Error(), "没法确认") {
		t.Errorf("「说不清」必须如实说没法确认：%v", err)
	}
	if strings.Contains(err.Error(), "检测到妙手正在运行") {
		t.Errorf("连看都没看到，不许说「检测到妙手正在运行」：%v", err)
	}
	if !strings.Contains(err.Error(), "一个文件都没删") {
		t.Errorf("失败话术要说清「一个文件都没删」：%v", err)
	}
}

// ── 假文件系统（只给"固定落点存在吗"这条判据用；其余方法一律回空）──────────────

// emptyFS 是"什么文件都没有"。
type emptyFS struct{}

func (emptyFS) IsFile(string) bool                     { return false }
func (emptyFS) IsDir(string) bool                      { return false }
func (emptyFS) Exists(string) bool                     { return false }
func (emptyFS) StatSize(string) (int64, bool)          { return 0, false }
func (emptyFS) ReadText(string) (string, error)        { return "", errors.New("empty FS") }
func (emptyFS) SHA256Stream(string) (string, error)    { return "", errors.New("empty FS") }
func (emptyFS) Glob(string, string) []string           { return nil }
func (emptyFS) Rglob(string, string) []string          { return nil }
func (emptyFS) WriteText(string, string, string) error { return nil }
func (emptyFS) MkdirAll(string) error                  { return nil }
func (emptyFS) CopyFile(string, string) error          { return nil }
func (emptyFS) RemoveAll(string) error                 { return nil }

// filesFS 是"只有这几份文件存在"。
type filesFS struct{ files map[string]bool }

func (f filesFS) IsFile(path string) bool              { return f.files[path] }
func (filesFS) IsDir(string) bool                      { return false }
func (f filesFS) Exists(path string) bool              { return f.files[path] }
func (filesFS) StatSize(string) (int64, bool)          { return 0, false }
func (filesFS) ReadText(string) (string, error)        { return "", errors.New("files FS") }
func (filesFS) SHA256Stream(string) (string, error)    { return "", errors.New("files FS") }
func (filesFS) Glob(string, string) []string           { return nil }
func (filesFS) Rglob(string, string) []string          { return nil }
func (filesFS) WriteText(string, string, string) error { return nil }
func (filesFS) MkdirAll(string) error                  { return nil }
func (filesFS) CopyFile(string, string) error          { return nil }
func (filesFS) RemoveAll(string) error                 { return nil }
