package win_test

// 「安装前先把本根里正在跑的妙手停掉」的判据（用户 2026-09-24 报的
// 「没装成功：remove D:\DeployFix\app\DeployFix\DeployFix.exe: Access is denied.」）。
//
// 三层判据，一层都不能少：
//  ① **归属**：只认可执行文件路径在安装根之下的进程（`D:\DeployFixX` 不算 `D:\DeployFix` 的）；
//  ② **说不清就回错**：没有 PowerShell / 命令失败 ⇒ 回错（调用方据此"一个文件都不删"）；
//  ③ **次序**：`PerformInstall` 必须在**任何删除之前**调它，且它回错时 `ClientInstall` 一次都不调
//     （这一条是"旧安装不会被删残"的全部保证）。
//
// 全程假件：一次子进程都不起（`go-lessons.md` 第 55 条那一族）。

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
	// 脚本那边按前缀筛（`D:\DeployFixX` 在真机上不会被列出来）；这一层只保证**解析**不吞行。
	if len(running) != 2 {
		t.Fatalf("解析出的行数不对：%v", running)
	}
	if running[0].PID != 4321 || running[1].PID != 777 {
		t.Errorf("pid 解析不对：%v", running)
	}
	if !strings.HasSuffix(running[0].Path, `DeployFix.exe`) {
		t.Errorf("路径解析不对：%q", running[0].Path)
	}
	// ① 归属判据在**给 PowerShell 的那段脚本里**：前缀必须去掉尾部分隔符，否则
	//    `D:\DeployFix\` 会把 `D:\DeployFixX\…` 也算进来（真机上就是"杀了别人的进程"）。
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
	// ② 没有 PowerShell ⇒ **回错**（绝不当成"没有在跑"）。
	//
	// 假文件系统 + `OSName=posix` 是**判据的一部分**：真机上的固定落点（`%SystemRoot%…`）
	// 与原生枚举只在 Windows 上存在，装上真件会让这条判据跟着"跑测试那台机器"变
	// （§10.4 第 208 条：判据必须对被测行为敏感、对宿主不敏感）。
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
	// ① 列到两个 ⇒ 两次 taskkill（带 /T /F）⇒ 再列一次（空）⇒ 无错。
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

	// ② 一个都没在跑 ⇒ **一次杀都不发**（正常情形）。
	quiet, quietCalls := stopFakeDeps(t, []runResult{{Result: &win.RunResult{Code: 0}}})
	stopped, err = win.StopRunningClient(quiet, `D:\DeployFix`)
	if err != nil || len(stopped) != 0 {
		t.Errorf("没在跑时应当 (空, nil)：%v %v", stopped, err)
	}
	if len(*quietCalls) != 1 {
		t.Errorf("没在跑时只该列一次：%d", len(*quietCalls))
	}

	// ③ 停完还在 ⇒ **回错**（`taskkill` 回 0 不等于进程没了）。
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

// TestPerformInstallStopsRunningBeforeAnyDeletion ③：**次序**判据 —— 这是"旧安装不会被删残"
// 的全部保证。两条：① 先停后装（调用次序）；② 停不掉 ⇒ `ClientInstall` 一次都不许调。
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

	// ② 停不掉 ⇒ 一个文件都不许动。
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

	// ③ 空缝 ⇒ 整段不做（参考实现那条路一个调用都不多做 —— 金标的 calls 靠这一条不变）。
	if _, err := win.PerformInstall(deps, "payload.zip", win.PerformInstallOptions{
		Root: `D:\DeployFix`, Say: func(string) {},
	}); err != nil {
		t.Fatalf("空缝时安装不该失败：%v", err)
	}
}

// ── 2026-10-21 现场的两条判据（另一台电脑上"找不到 PowerShell" + 安装根是 posix 形态）──

// TestRunningUnderNormalizesPosixShapedRoot：安装根是**契约形态**（`C:/Users/…/DeployFix`，
// 用户日志里就是那样），而进程路径永远是反斜杠 ⇒ 前缀比较必须先把根统一成反斜杠形态。
//
// 反证：不统一的话，那条 PowerShell 的比较**永远不匹配** ⇒ "先停掉正在跑的妙手"形同虚设
// （旧安装照样被删残 —— 正是这个函数存在的理由）。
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

// TestRunningUnderFallsBackToWellKnownPowerShell：PATH 里没有 PowerShell 时，按 Windows 的
// **固定落点**再找一次（用户 2026-10-21 现场：SETUP 第一步就因"找不到 PowerShell"失败）。
func TestRunningUnderFallsBackToWellKnownPowerShell(t *testing.T) {
	wellKnown := `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	deps := win.System(win.SystemOptions{GateEnv: func(string) string { return "" }})
	deps.Which = func(string) string { return "" }
	// 固定落点这条判据**不许**让原生枚举兜底（否则 Windows 上测的就不是这一档了）。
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

// TestPerformInstallSaysCannotTellHonestly：**说不清**时不许说"检测到妙手正在运行"
// （用户 2026-10-21 看到的正是这句，而真相是连看都没看到）。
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
