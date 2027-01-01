package win_test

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
	want := "action,before,ok,steps,after,reason"
	if got := strings.Join(p1Keys(value), ","); got != want {
		t.Errorf("新分支的键序不对\n  want %s\n  got  %s", want, got)
	}
}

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

func TestInstallDockerStartsADesktopFoundViaCandidate(t *testing.T) {
	perUser := `C:\Users\probe\AppData\Local\Docker\Docker Desktop.exe`
	fake := &p1DockerFake{admin: false, docker: `C:\Docker\docker.exe`,
		desktops: map[string]bool{perUser: true}}
	opts := p1DockerOptions(fake, 0)
	opts.DesktopExe = ""
	opts.DesktopCandidates = []string{perUser, win.DockerDesktopExe}
	if _, err := win.InstallDocker(p1DockerDeps(), opts); err != nil {
		t.Fatalf("InstallDocker 报错：%v", err)
	}
	if len(fake.launched) != 1 || fake.launched[0] != perUser {
		t.Fatalf("候选里的 per-user 路径没被用上：launched=%v", fake.launched)
	}
}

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
