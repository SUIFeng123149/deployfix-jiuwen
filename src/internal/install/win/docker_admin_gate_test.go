package win_test

// v0.56.63（用户第 1 条）：「安装时选择启动docker并不能成功拉起docker」—— 三条判据。
//
//	① **管理员门只拦"装"**：Docker 已装、只是没在跑 ⇒ 非管理员也要**真的去启动它**。
//	   参考实现把 `if not is_admin(...): return blocked` 判在 `if state["installed"]` **之前**
//	   ⇒ 这一档必然 blocked、一个进程都不起；而 `DeployFix-Setup.exe` 的清单是 **asInvoker**
//	   （双击不弹 UAC，D4 又明令不代跑提权）⇒ 用户在向导里勾了也永远拉不起来。
//	② **边界不许放宽**：未装 + 非管理员仍然 `blocked + needs_admin`（一个字都不多放）。
//	③ **候选表**（`DesktopCandidates`）：装在 `%LOCALAPPDATA%\Docker`（per-user）的机器上
//	   也找得到 exe；候选为空 ⇒ 逐字节等于参考实现（`dockersetup` 金标 29 例的前提）。
//
// 与金标的分工：金标那 29 例是"参考实现怎么答"的逐条对账，**盖不到**这一格
// （`cases.json` 里 `installed=true` 的两例都是 `admin=true`）—— 所以这四条在这里钉。

import (
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
)

// p1Keys 取保序键名（`CanonicalString` 会按键排序，判不出顺序）。
func p1Keys(value *pyjson.Object) []string {
	out := []string{}
	for _, field := range value.Fields() {
		out = append(out, field.Key)
	}
	return out
}

// p1Get 取结果里的一格（缺了就当场红 —— 不静默当零值）。
func p1Get(t *testing.T, value *pyjson.Object, key string) any {
	t.Helper()
	got, ok := value.Get(key)
	if !ok {
		t.Fatalf("结果里没有 %q 这一格：%v", key, value)
	}
	return got
}

type p1DockerFake struct {
	admin    bool
	docker   string
	desktops map[string]bool // 只有这些路径"存在"
	engineOK bool
	launched []string
	said     []string
}

func (f *p1DockerFake) run(argv []string, options win.RunOptions) (*win.RunResult, error) {
	joined := strings.Join(argv, " ")
	switch {
	case len(argv) >= 2 && argv[0] == "net" && argv[1] == "session":
		if f.admin {
			return &win.RunResult{Code: 0}, nil
		}
		return &win.RunResult{Code: 2, Stderr: "Access is denied."}, nil
	case f.docker != "" && argv[0] == f.docker && strings.Contains(joined, "version"):
		if f.engineOK {
			return &win.RunResult{Code: 0, Stdout: "29.7.2"}, nil
		}
		return &win.RunResult{Code: 1, Stdout: "engine starting"}, nil
	}
	return &win.RunResult{Code: 1}, nil
}

func (f *p1DockerFake) which(name string) string {
	if name == "docker" {
		return f.docker
	}
	return ""
}

func (f *p1DockerFake) exists(path string) bool { return f.desktops[path] }

func (f *p1DockerFake) launch(exe string) error {
	f.launched = append(f.launched, exe)
	return nil
}

func (f *p1DockerFake) say(text string) { f.said = append(f.said, text) }

func p1DockerOptions(fake *p1DockerFake, wait int) win.DockerOptions {
	return win.DockerOptions{
		Runner:     fake.run,
		Which:      fake.which,
		Environ:    func(string) string { return "" },
		OSName:     func() string { return "nt" },
		Exists:     fake.exists,
		DesktopExe: win.DockerDesktopExe,
		Launcher:   fake.launch,
		Say:        fake.say,
		Now:        func() time.Time { return time.Unix(0, 0) },
		Sleep:      func(time.Duration) {},
		WaitS:      &wait,
	}
}

func p1DockerDeps() win.Deps {
	return win.Deps{ErrorType: func(error) string { return "OSError" }}
}

// ① 已装未跑 + 非管理员 ⇒ **不再 blocked**，而且真的去启动那个 exe。
func TestInstallDockerLaunchesInstalledDesktopWithoutAdmin(t *testing.T) {
	fake := &p1DockerFake{admin: false, docker: `C:\Docker\docker.exe`,
		desktops: map[string]bool{win.DockerDesktopExe: true}}
	value, err := win.InstallDocker(p1DockerDeps(), p1DockerOptions(fake, 0))
	if err != nil {
		t.Fatalf("InstallDocker 报错：%v", err)
	}
	if got := p1Get(t, value, "action").(string); got == "blocked" {
		t.Fatalf("已装未跑 + 非管理员仍被 blocked（用户报的就是这一档）：%v", value)
	}
	if len(fake.launched) != 1 || fake.launched[0] != win.DockerDesktopExe {
		t.Fatalf("没有真的去启动 Docker Desktop.exe：launched=%v", fake.launched)
	}
	if !strings.Contains(strings.Join(fake.said, "\n"), "已安装 Docker Desktop，直接启动并等就绪") {
		t.Errorf("缺「已装、直接启动」那一句（用户要看得见的证据）：%v", fake.said)
	}
	// 新分支的**键序**（参考实现里这一格是 blocked ⇒ 没有这个形状）：`after` 与 `reason`
	// 由 `dockerSet` 依次追加，`ok` 已在原位 ⇒ action, before, ok, steps, after, reason。
	want := "action,before,ok,steps,after,reason"
	if got := strings.Join(p1Keys(value), ","); got != want {
		t.Errorf("新分支的键序不对\n  want %s\n  got  %s", want, got)
	}
}

// ② 未装 + 非管理员 ⇒ 仍然 blocked（放宽的**边界**）。
func TestInstallDockerStillBlocksWhenNothingInstalledWithoutAdmin(t *testing.T) {
	fake := &p1DockerFake{admin: false, docker: "", desktops: map[string]bool{}}
	value, err := win.InstallDocker(p1DockerDeps(), p1DockerOptions(fake, 0))
	if err != nil {
		t.Fatalf("InstallDocker 报错：%v", err)
	}
	if got := p1Get(t, value, "action").(string); got != "blocked" {
		t.Fatalf("未装 + 非管理员必须仍然 blocked，实际 action=%q", got)
	}
	if !p1Get(t, value, "needs_admin").(bool) {
		t.Error("blocked 那一档必须带 needs_admin=true（页面据此给「以管理员身份重跑」）")
	}
	if len(fake.launched) != 0 {
		t.Errorf("blocked 档一个进程都不许起：launched=%v", fake.launched)
	}
}

// ③ 候选表：常量路径不存在、per-user 那条存在 ⇒ 用候选（不再"找不到 exe 却白等"）。
func TestInstallDockerStartsADesktopFoundViaCandidate(t *testing.T) {
	perUser := `C:\Users\probe\AppData\Local\Docker\Docker Desktop.exe`
	fake := &p1DockerFake{admin: false, docker: `C:\Docker\docker.exe`,
		desktops: map[string]bool{perUser: true}}
	opts := p1DockerOptions(fake, 0)
	opts.DesktopExe = "" // 生产装配里 `DesktopExe` 是空的 ⇒ 走候选表
	opts.DesktopCandidates = []string{perUser, win.DockerDesktopExe}
	if _, err := win.InstallDocker(p1DockerDeps(), opts); err != nil {
		t.Fatalf("InstallDocker 报错：%v", err)
	}
	if len(fake.launched) != 1 || fake.launched[0] != perUser {
		t.Fatalf("候选里的 per-user 路径没被用上：launched=%v", fake.launched)
	}
}

// ④ 候选**一个都不存在** ⇒ 仍回落到常量那条、如实说"没找到"（不假装找到了）。
func TestInstallDockerFallsBackToConstantWhenNoCandidateExists(t *testing.T) {
	fake := &p1DockerFake{admin: true, docker: `C:\Docker\docker.exe`, desktops: map[string]bool{}}
	opts := p1DockerOptions(fake, 0)
	opts.DesktopExe = "" // 同上：走候选表
	opts.DesktopCandidates = []string{`C:\Users\probe\AppData\Local\Docker\Docker Desktop.exe`}
	value, err := win.InstallDocker(p1DockerDeps(), opts)
	if err != nil {
		t.Fatalf("InstallDocker 报错：%v", err)
	}
	if len(fake.launched) != 0 {
		t.Fatalf("一个候选都不存在时不该启动任何东西：launched=%v", fake.launched)
	}
	if !strings.Contains(strings.Join(fake.said, "\n"), "没找到 Docker Desktop.exe") {
		t.Errorf("缺「没找到」那一句：%v", fake.said)
	}
	_ = value
}
