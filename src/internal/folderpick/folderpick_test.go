package folderpick_test

// 这一层的行为面单测（P3 第十三块）。
//
// **真原语、真 IO**（不许打桩充数）：
//   - `TestChooseFolderReallySpawnsThePicker` / `TestMainReallySpawnsThePicker` 走的是
//     **真的 `proc.RunText`**：起的是**测试二进制自己**（`os.Args[0]` + `pick-folder <initial>`），
//     `TestMain` 里那一格就是"子命令那一侧"的实现 —— 真 exec、真管道、真 JSON 过 stdio。
//     这也正好是引擎用它的方式（`PickerCommand` = `[selfExe, "pick-folder", initial]`）。
//   - 平台选择器（zenity / osascript / powershell）在这台机器上不一定存在 ⇒ `Pick` 的真进程
//     那一条用"把平台选择器的 argv 换成测试二进制的子命令"的注入 `Run`（**仍是真子进程**）。
//   - 注入式假件只用来驱动"子进程返回了奇怪的东西"那几条分支（超时 / 起不来 / 没输出 /
//     看不懂 / `error` 键）——参考实现自己就有 `runner` 这个形参，那不是我们发明的缝。

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/folderpick"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
)

// TestMain 是**双身份**的：父进程里跑测试；子进程（`pick-folder` 子命令）里按
// `FOLDERPICK_HELPER` 打一行 JSON 然后退出。
//
// 为什么必须这样：`PickerCommand()` 的 argv 是 `[selfExe, "pick-folder", initial]`，
// 而 `selfExe` 在生产里就是引擎自己。测试二进制**就是**那个"自己" —— 于是这一条能
// 端到端地真跑一次"引擎起自己弹选择器"的协议（真子进程 + 真 stdio），而不用先装 zenity。
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "pick-folder" {
		os.Exit(helperMain())
	}
	os.Exit(m.Run())
}

// helperMain 是"子命令那一侧"：按 `FOLDERPICK_HELPER` 决定打什么（默认打选中的路径）。
func helperMain() int {
	step := os.Getenv("FOLDERPICK_HELPER")
	switch step {
	case "junk":
		_, _ = io.WriteString(os.Stdout, "tkinter 的一句警告\n这不是 JSON\n")
		return 1
	case "silent":
		return 139
	case "warning-then-json":
		_, _ = io.WriteString(os.Stdout, "警告：字体缺失\n"+
			`{"path": "`+os.Getenv("FOLDERPICK_HELPER_PATH")+`"}`+"\n")
		return 0
	case "plain":
		// 平台选择器那一侧：**只打一行路径**（zenity/osascript 的输出形状）——
		// `Pick` 拿的就是它，不是 folder_pick 的 JSON 协议。
		_, _ = io.WriteString(os.Stdout, os.Getenv("FOLDERPICK_HELPER_PATH")+"\n")
		return 0
	case "cancelled":
		_, _ = io.WriteString(os.Stdout, `{"cancelled": true}`+"\n")
		return 0
	case "error-key":
		_, _ = io.WriteString(os.Stdout, `{"error": "没有 DISPLAY，弹不出来"}`+"\n")
		return 0
	default:
		_, _ = io.WriteString(os.Stdout,
			`{"path": "`+os.Getenv("FOLDERPICK_HELPER_PATH")+`"}`+"\n")
		return 0
	}
}

// realDeps 是"真起子进程"的那一份：`Run` = `proc.RunText`，`SelfExe` = 测试二进制自己。
func realDeps() folderpick.Deps {
	return folderpick.Deps{
		GOOS:     "linux",
		SelfExe:  func() string { return os.Args[0] },
		LookPath: func(string) (string, bool) { return "", false },
		Run:      proc.RunText,
	}
}

// TestChooseFolderReallySpawnsThePicker：真起子进程（自己），真 JSON 回来。
func TestChooseFolderReallySpawnsThePicker(t *testing.T) {
	chosen := t.TempDir()
	t.Setenv("FOLDERPICK_HELPER", "json")
	t.Setenv("FOLDERPICK_HELPER_PATH", chosen)

	payload := realDeps().ChooseFolder("D:/初始目录", 60)
	if ok, _ := payload.Get("ok"); ok != true {
		t.Fatalf("真子进程应当回 ok=true，实际 %s", mustSerialize(t, payload))
	}
	path, _ := payload.Get("path")
	if path != chosen {
		t.Errorf("选中的路径应当是 %q，实际 %v", chosen, path)
	}
}

// TestChooseFolderRealCancelled：子进程回 `{"cancelled": true}` → 取消那条话术。
func TestChooseFolderRealCancelled(t *testing.T) {
	t.Setenv("FOLDERPICK_HELPER", "cancelled")
	payload := realDeps().ChooseFolder("", 60)
	if got := mustSerialize(t, payload); got != `{"ok": false, "cancelled": true, "message": "已取消选择"}` {
		t.Errorf("取消分支的形状不对：%s", got)
	}
}

// TestChooseFolderRealJunkOutput：子进程吐非 JSON（真 rc≠0）→ "没有返回结果"那条。
func TestChooseFolderRealJunkOutput(t *testing.T) {
	t.Setenv("FOLDERPICK_HELPER", "junk")
	payload := realDeps().ChooseFolder("", 60)
	got := mustSerialize(t, payload)
	if !strings.Contains(got, "选择器没有返回结果（退出码 1）") ||
		!strings.Contains(got, "tkinter 的一句警告") || !strings.Contains(got, "（请手动输入路径）") {
		t.Errorf("`没有返回结果` 那条话术不对：%s", got)
	}
}

// TestChooseFolderRealSilentExit：子进程什么都不打（rc 139）→ detail 是"无输出"。
func TestChooseFolderRealSilentExit(t *testing.T) {
	t.Setenv("FOLDERPICK_HELPER", "silent")
	payload := realDeps().ChooseFolder("", 60)
	got := mustSerialize(t, payload)
	if !strings.Contains(got, "选择器没有返回结果（退出码 139）：无输出（请手动输入路径）") {
		t.Errorf("`无输出` 那条话术不对：%s", got)
	}
}

// TestChooseFolderRealTakesTheLastJsonLine：stdout 里夹了警告行 → 只认**最后一行** JSON。
func TestChooseFolderRealTakesTheLastJsonLine(t *testing.T) {
	t.Setenv("FOLDERPICK_HELPER", "warning-then-json")
	t.Setenv("FOLDERPICK_HELPER_PATH", "/opt/last-line")
	payload := realDeps().ChooseFolder("", 60)
	if got := mustSerialize(t, payload); got != `{"ok": true, "path": "/opt/last-line"}` {
		t.Errorf("取最后一行 JSON 那条分支不对：%s", got)
	}
}

// TestMainReallySpawnsThePicker：`Main` 在真子进程上端到端跑一遍（就是引擎用它的方式）。
func TestMainReallySpawnsThePicker(t *testing.T) {
	t.Setenv("FOLDERPICK_HELPER", "plain")
	t.Setenv("FOLDERPICK_HELPER_PATH", "/opt/main-real")
	buffer := &strings.Builder{}
	if code := realPickerDeps().Main([]string{"/opt/initial"}, buffer); code != 0 {
		t.Fatalf("退出码应当是 0，实际 %d（输出 %s）", code, buffer.String())
	}
	if got := buffer.String(); got != `{"path": "/opt/main-real"}`+"\n" {
		t.Errorf("Main 的输出应当是**一行 JSON**（Python 默认分隔符 + 换行），实际 %q", got)
	}
}

// realPickerDeps 是"`Pick` 真起子进程"的那一份：`LookPath` 假装 PATH 上有 zenity，
// `Run` 把它换成**测试二进制的 `pick-folder` 子命令**（真 exec、真 stdio；zenity 不装在这台机器上）。
//
// 这是本轮唯一一处必须换 argv 的地方，理由如实写清：**契约是"起一个短命进程、拿它的一行输出"**，
// 至于那个进程是 zenity 还是我们的测试二进制，不是契约（平台选择器由 `acceptance/47` 在真机上 WARN）。
func realPickerDeps() folderpick.Deps {
	deps := realDeps()
	deps.LookPath = func(name string) (string, bool) {
		return "/usr/bin/" + name, name == "zenity"
	}
	deps.Run = func(_ []string, opts proc.Options) (*proc.Result, error) {
		return proc.RunText([]string{os.Args[0], "pick-folder", ""}, opts)
	}
	return deps
}

// TestPickReallySpawnsThePicker：`Pick` 的真子进程那一支（拿一行路径）。
func TestPickReallySpawnsThePicker(t *testing.T) {
	t.Setenv("FOLDERPICK_HELPER", "plain")
	t.Setenv("FOLDERPICK_HELPER_PATH", "/opt/picked")
	chosen, err := realPickerDeps().Pick("D:/初始")
	if err != nil {
		t.Fatalf("Pick 不该报错：%v", err)
	}
	if chosen != "/opt/picked" {
		t.Errorf("选中的路径应当是 /opt/picked，实际 %q", chosen)
	}
}

// TestPickUnavailableIsLoud：这台机器上没有可用的选择器 → `PickUnavailable`（**不是空串**）。
func TestPickUnavailableIsLoud(t *testing.T) {
	deps := folderpick.Deps{
		GOOS:     "linux",
		SelfExe:  func() string { return "/exe" },
		LookPath: func(string) (string, bool) { return "", false },
		Run:      proc.RunText,
	}
	_, err := deps.Pick("")
	if err == nil {
		t.Fatal("没有可用选择器时不许静默回空串 —— 那会被当成「用户取消了」")
	}
	if !folderpick.IsPickUnavailable(err) {
		t.Fatalf("应当是 PickUnavailable，实际 %T: %v", err, err)
	}
	if !strings.Contains(err.Error(), "本机没有可用的图形界面") {
		t.Errorf("文案应当是「本机没有可用的图形界面（…）」：%s", err.Error())
	}
}

// ── 注入式假件驱动的五条分支（参考实现自己就有 `runner` 这个形参）──────────────

type fakeRun struct {
	result *proc.Result
	err    error
	calls  []string
}

func (f *fakeRun) run(argv []string, opts proc.Options) (*proc.Result, error) {
	f.calls = append(f.calls, strings.Join(argv, " ")+"|"+opts.Timeout.String())
	return f.result, f.err
}

func fakeDeps(run *fakeRun) folderpick.Deps {
	return folderpick.Deps{
		GOOS:    "linux",
		SelfExe: func() string { return "<EXE>" },
		// 假装 PATH 上有 zenity：这样 `pick` 才会真的走到 `Run`（否则先撞"没有可用的图形界面"）。
		LookPath: func(name string) (string, bool) { return "/usr/bin/" + name, name == "zenity" },
		Run:      run.run,
	}
}

// TestChooseFolderInjectedBranches 五条"子进程行为"各自的话术（一条都不许混）。
func TestChooseFolderInjectedBranches(t *testing.T) {
	cases := []struct {
		name   string
		result *proc.Result
		err    error
		want   string
	}{
		{"超时", nil, fmt.Errorf("%w（%s）", proc.ErrTimeout, 300*time.Second),
			`{"ok": false, "message": "选择器超过 300s 没返回（已放弃等待，可手动输入路径）"}`},
		{"起不来", nil, &os.PathError{Op: "fork", Path: "zenity", Err: os.ErrNotExist},
			`{"ok": false, "message": "起不了目录选择器：FileNotFoundError: fork zenity: file does not exist（请手动输入路径）"}`},
		{"看不懂", &proc.Result{Stdout: "{这不是 JSON\n", ReturnCode: 0}, nil,
			`{"ok": false, "message": "选择器返回的内容看不懂（请手动输入路径）"}`},
		{"error 键", &proc.Result{Stdout: `{"error": "没有 DISPLAY"}` + "\n", ReturnCode: 0}, nil,
			`{"ok": false, "message": "这台机器弹不出目录选择器：没有 DISPLAY（请手动输入路径）"}`},
		{"path 非字符串", &proc.Result{Stdout: `{"path": 5}` + "\n", ReturnCode: 0}, nil,
			`{"ok": true, "path": "5"}`},
	}
	for _, row := range cases {
		t.Run(row.name, func(t *testing.T) {
			run := &fakeRun{result: row.result, err: row.err}
			got := mustSerialize(t, fakeDeps(run).ChooseFolder("", 300))
			if got != row.want {
				t.Errorf("话术不对\n  期望: %s\n  实际: %s", row.want, got)
			}
			if len(run.calls) != 1 || !strings.HasPrefix(run.calls[0], "<EXE> pick-folder |") {
				t.Errorf("argv 应当是**冻结产物**那一支（`[selfExe, pick-folder, initial]`），实际 %v",
					run.calls)
			}
		})
	}
}

// TestChooseFolderTruncatesDetailTo200：细节文本截断到 200 个**字符**（不是字节）。
func TestChooseFolderTruncatesDetailTo200(t *testing.T) {
	long := strings.Repeat("警", 300)
	run := &fakeRun{result: &proc.Result{Stdout: long + "\n", ReturnCode: 7}}
	got := mustSerialize(t, fakeDeps(run).ChooseFolder("", 300))
	want := `{"ok": false, "message": "选择器没有返回结果（退出码 7）：` +
		strings.Repeat("警", 200) + `（请手动输入路径）"}`
	if got != want {
		t.Errorf("截断到 200 字符那条不对\n  期望: %s\n  实际: %s", want, got)
	}
}

// TestPickerCommandIsAlwaysTheFrozenForm：Go 只有一种 argv（**有意差异**，逐条登记）。
func TestPickerCommandIsAlwaysTheFrozenForm(t *testing.T) {
	deps := folderpick.Deps{GOOS: "linux", SelfExe: func() string { return "/opt/DeployFix" },
		LookPath: func(string) (string, bool) { return "", false }, Run: proc.RunText}
	got := deps.PickerCommand("D:/初始")
	want := []string{"/opt/DeployFix", "pick-folder", "D:/初始"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("PickerCommand 应当恒回冻结产物那一支 %v，实际 %v", want, got)
	}
	if empty := deps.PickerCommand(""); empty[2] != "" {
		t.Errorf("空 initial 应当原样传空串，实际 %q", empty[2])
	}
}

// TestMainExitCodes：`Main` 的退出码（2 = 拿不到 GUI / 起不来；0 = 成功或取消）。
//
// **如实登记**：参考实现的三档里，**退出码 3**（`pick` 抛出非 `PickUnavailable` 的异常，
// 例如 `askdirectory` 在坏掉的 Tk 上崩）在 Go 侧**目前不可达** —— Go 的 `Pick` 只有两条失败路：
// ① 这台机器上没有可用的选择器命令、② 选择器起不来；两条在参考实现里都对应 `PickUnavailable`
// （"没有 tkinter" 与 "`tk.Tk()` 打不开"）。`Main` 仍照抄三档（代码形状不变），
// 但触发 3 的那条路要等 Go 侧真长出别的失败模式；差异记在 `docs/dev/go-architecture.md` 的有意差异里。
func TestMainExitCodes(t *testing.T) {
	unavailable := folderpick.Deps{GOOS: "linux", SelfExe: func() string { return "/exe" },
		LookPath: func(string) (string, bool) { return "", false }, Run: proc.RunText}
	buffer := &strings.Builder{}
	if code := unavailable.Main(nil, buffer); code != 2 {
		t.Errorf("拿不到 GUI 应当是退出码 2，实际 %d（%s）", code, buffer.String())
	}
	if !strings.HasPrefix(buffer.String(), `{"error": "本机没有可用的图形界面`) {
		t.Errorf("退出码 2 那一行的形状不对：%s", buffer.String())
	}

	// 选择器起不来（真 OSError 那一档）→ 也是退出码 2（参考实现把它包成 `PickUnavailable`）。
	broken := fakeDeps(&fakeRun{err: errors.New("boom")})
	buffer.Reset()
	if code := broken.Main([]string{"x"}, buffer); code != 2 {
		t.Errorf("选择器起不来应当是退出码 2，实际 %d（%s）", code, buffer.String())
	}
	if !strings.Contains(buffer.String(), "打不开图形界面（OSError: boom）") {
		t.Errorf("退出码 2 那一行的文案不对：%s", buffer.String())
	}

	cancelled := folderpick.Deps{GOOS: "linux", SelfExe: func() string { return "/exe" },
		LookPath: func(name string) (string, bool) { return "/usr/bin/" + name, name == "zenity" },
		Run:      func([]string, proc.Options) (*proc.Result, error) { return &proc.Result{}, nil }}
	buffer.Reset()
	if code := cancelled.Main(nil, buffer); code != 0 {
		t.Errorf("取消应当是退出码 0，实际 %d（%s）", code, buffer.String())
	}
	if buffer.String() != `{"cancelled": true}`+"\n" {
		// 平台选择器静默退出 → Pick 拿到空串 → 取消（与参考实现 `chosen or ""` 同口径）。
		t.Errorf("取消那一行的形状不对：%q", buffer.String())
	}
}

func mustSerialize(t *testing.T, payload any) string {
	t.Helper()
	text, err := pyjson.Serialize(payload)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	return text
}
