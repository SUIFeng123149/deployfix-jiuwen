package win_test

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
)

func TestGoldenDockersetup(t *testing.T) {
	const wantCases = 29

	cases, expected, err := golden.Load("dockersetup")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("dockersetup")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	if len(allowed) != 0 {
		t.Fatalf("dockersetup 不该有允许差异（有差异要么改 Go、要么在 docs_section 里登记）：%v", allowed)
	}
	seen := 0
	for _, group := range goldenDockerGroups() {
		bucket := golden.Obj(golden.Value(expected, group))
		if bucket == nil {
			t.Fatalf("金标里没有分组 %s", group)
		}
		for _, raw := range golden.Arr(cases, group+"_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			want := golden.Obj(golden.Value(bucket, id))
			if want == nil {
				t.Fatalf("用例 %s 在金标里没有期望值", id)
			}
			seen++
			got := runDockerCase(t, c)
			gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
			if gotCanon != wantCanon {
				t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
					shortenDocker(wantCanon, 1600), shortenDocker(gotCanon, 1600))
			}
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}

	constants := golden.Obj(golden.Value(expected, "constants"))
	if constants == nil {
		t.Fatal("金标里没有 constants 组")
	}
	got := pyjson.NewObjectFrom(pyjson.F("result", win.DockerConstants()), pyjson.F("calls", []any{}))
	if pyjson.CanonicalString(got) != pyjson.CanonicalString(constants) {
		t.Errorf("constants 不一致\n  参考: %s\n  Go  : %s",
			pyjson.CanonicalString(constants), pyjson.CanonicalString(got))
	}
}

func goldenDockerGroups() []string { return []string{"detect", "admin", "plan", "install", "misc"} }

func shortenDocker(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

type dockerFake struct {
	state   map[string]any
	calls   []any
	version int
}

func (f *dockerFake) record(key string, value any) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(key, value)))
}

func (f *dockerFake) str(key string) string {
	value, _ := f.state[key].(string)
	return value
}

func (f *dockerFake) flag(key string) bool {
	value, _ := f.state[key].(bool)
	return value
}

func (f *dockerFake) number(key string) int64 {
	switch value := f.state[key].(type) {
	case int64:
		return value
	case float64:
		return int64(value)
	case json.Number:
		if parsed, err := value.Int64(); err == nil {
			return parsed
		}
	}
	return 0
}

func (f *dockerFake) which(name string) string {
	f.record("which", name)
	return f.str(name)
}

func (f *dockerFake) environ(name string) string {
	f.record("environ", name)
	values, _ := f.state["environ"].(map[string]any)
	if values == nil {
		return ""
	}
	text, _ := values[name].(string)
	return text
}

func (f *dockerFake) exists(path string) bool {
	f.record("exists", path)
	return f.flag("desktop")
}

func (f *dockerFake) afterInstall() {
	if f.str("docker_after") != "" {
		f.state["docker"] = f.str("docker_after")
	}
	if f.flag("desktop_after") {
		f.state["desktop"] = true
	}
	if f.flag("engine_ok_after") {
		f.state["engine_ok"] = true
	}
}

func (f *dockerFake) run(argv []string, options win.RunOptions) (*win.RunResult, error) {
	list := make([]any, 0, len(argv))
	for _, item := range argv {
		list = append(list, item)
	}
	f.record("run", []any{list, int64(options.TimeoutSeconds)})
	head := argv[0]
	exe := f.str("docker")
	switch {
	case exe != "" && head == exe && containsString(argv, "version"):
		f.version++
		ready := f.flag("engine_ok")
		if after := f.number("ready_after"); after > 0 && int64(f.version) >= after {
			ready = true
		}
		if ready {
			return &win.RunResult{Code: 0, Stdout: f.str("engine_version")}, nil
		}
		return &win.RunResult{Code: 1, Stdout: f.str("engine_note")}, nil
	case exe != "" && head == exe && containsString(argv, "compose"):
		if f.flag("compose_ok") {
			version := f.str("compose_version")
			if version == "" {
				version = "Docker Compose version v2.29.0"
			}
			return &win.RunResult{Code: 0, Stdout: version}, nil
		}
		return &win.RunResult{Code: 1}, nil
	case head == "sc":
		line := f.str("service_line")
		if line == "" {
			return &win.RunResult{Code: 1}, nil
		}
		return &win.RunResult{Code: 0, Stdout: line}, nil
	case head == "net":
		if f.flag("admin") {
			return &win.RunResult{Code: 0}, nil
		}
		return &win.RunResult{Code: 2, Stderr: "Access is denied."}, nil
	case f.str("winget") != "" && head == f.str("winget"):
		f.afterInstall()
		return &win.RunResult{Code: int(f.number("winget_rc")), Stdout: f.str("winget_out")}, nil
	case len(argv) >= 3 && argv[1] == "install" && argv[2] == "--quiet":
		f.afterInstall()
		return &win.RunResult{Code: int(f.number("installer_rc")), Stdout: f.str("installer_out")}, nil
	}
	return &win.RunResult{Code: 1}, nil
}

func (f *dockerFake) download(url string, target string) error {
	f.record("download", []any{url, target})
	if f.flag("download_fails") {
		return errors.New("连接被重置")
	}
	return nil
}

func (f *dockerFake) launch(exe string) error {
	f.record("launch", exe)
	if f.flag("launch_fails") {
		return errors.New("Docker Desktop 起不来")
	}
	return nil
}

func (f *dockerFake) say(text string) { f.record("say", text) }

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func dockerCaseState(c *pyjson.Object) map[string]any {
	out := map[string]any{}
	state := golden.Obj(golden.Value(c, "state"))
	if state == nil {
		return out
	}
	for _, field := range state.Fields() {
		out[field.Key] = field.Value
	}
	if values, ok := out["environ"].(*pyjson.Object); ok {
		inner := map[string]any{}
		for _, field := range values.Fields() {
			inner[field.Key] = field.Value
		}
		out["environ"] = inner
	}
	return out
}

func newDockerFake(c *pyjson.Object) *dockerFake {
	return &dockerFake{state: dockerCaseState(c)}
}

func dockerOSName(fake *dockerFake) func() string {
	name := fake.str("os_name")
	if name == "" {
		name = "posix"
	}
	return func() string { return name }
}

func runDockerCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake := newDockerFake(c)
	opts := win.DockerOptions{
		Runner:     fake.run,
		Which:      fake.which,
		Environ:    fake.environ,
		OSName:     dockerOSName(fake),
		Exists:     fake.exists,
		DesktopExe: win.DockerDesktopExe,
		Say:        fake.say,
		Downloader: fake.download,
		Launcher:   fake.launch,
		Now:        func() time.Time { return time.Unix(0, 0) },
		Sleep:      func(time.Duration) {},
	}
	deps := win.Deps{ErrorType: func(error) string { return "OSError" }}

	var result any
	switch fn := golden.Str(c, "fn"); fn {
	case "detect":
		value, err := win.DetectDocker(deps, opts)
		if err != nil {
			t.Fatalf("detect 报错：%v", err)
		}
		result = value
	case "is_admin":
		value, err := win.IsAdmin(deps, opts)
		if err != nil {
			t.Fatalf("is_admin 报错：%v", err)
		}
		result = value
	case "plan":
		value, err := win.PlanDocker(deps, opts)
		if err != nil {
			t.Fatalf("plan 报错：%v", err)
		}
		result = value
	case "install":
		if golden.Has(c, "wait_s") {
			wait := int(golden.Int(c, "wait_s"))
			opts.WaitS = &wait
		}
		value, err := win.InstallDocker(deps, opts)
		if err != nil {
			t.Fatalf("install 报错（金标用例全在参考实现不抛的那几条出口上）：%v", err)
		}
		result = value
	case "relaunch":
		value, err := win.RelaunchAsAdmin(deps, opts, []string{})
		if err != nil {
			t.Fatalf("relaunch 报错：%v", err)
		}
		result = value
	default:
		t.Fatalf("未知 fn：%s", fn)
	}
	calls := fake.calls
	if calls == nil {
		calls = []any{}
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", calls))
}

func TestDockerResultKeyOrderMatchesReference(t *testing.T) {
	fake := &dockerFake{state: map[string]any{
		"os_name": "nt",
		"docker":  "",
		"environ": map[string]any{"LOCALAPPDATA": "C:/Users/tester/AppData/Local"},
	}}
	opts := win.DockerOptions{
		Runner: fake.run, Which: fake.which, Environ: fake.environ, OSName: dockerOSName(fake),
		Exists: fake.exists, DesktopExe: win.DockerDesktopExe, Say: fake.say,
		Downloader: fake.download, Launcher: fake.launch,
	}
	deps := win.Deps{ErrorType: func(error) string { return "OSError" }}

	state, err := win.DetectDocker(deps, opts)
	if err != nil {
		t.Fatalf("detect 报错：%v", err)
	}
	wantDetect := []string{"docker", "compose", "desktop", "service", "engine_ok",
		"engine_version", "engine_note", "winget", "localappdata", "installed"}
	if got := keyOrder(state); strings.Join(got, ",") != strings.Join(wantDetect, ",") {
		t.Errorf("detect 的键序与参考实现不一致\n  want %v\n  got  %v", wantDetect, got)
	}

	plan, err := win.PlanDocker(deps, opts)
	if err != nil {
		t.Fatalf("plan 报错：%v", err)
	}
	wantPlan := []string{"need_ask", "kind", "state", "blocked", "message"}
	if got := keyOrder(plan); strings.Join(got, ",") != strings.Join(wantPlan, ",") {
		t.Errorf("plan 的键序与参考实现不一致\n  want %v\n  got  %v", wantPlan, got)
	}

	result, err := win.InstallDocker(deps, opts)
	if err != nil {
		t.Fatalf("install 报错：%v", err)
	}
	wantBlocked := []string{"action", "before", "ok", "steps", "needs_admin", "reason"}
	if got := keyOrder(result); strings.Join(got, ",") != strings.Join(wantBlocked, ",") {
		t.Errorf("install（blocked）的键序与参考实现不一致\n  want %v\n  got  %v", wantBlocked, got)
	}
}

func keyOrder(object *pyjson.Object) []string {
	out := []string{}
	for _, field := range object.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func TestInstallDockerWaitDefaultIsTwoForty(t *testing.T) {
	clock := float64(0)
	sleeps := 0
	fake := &dockerFake{state: map[string]any{
		"os_name": "nt",
		"docker":  "/usr/bin/docker",
		"admin":   true,
		"environ": map[string]any{"LOCALAPPDATA": "C:/Users/tester/AppData/Local"},
	}}
	opts := win.DockerOptions{
		Runner: fake.run, Which: fake.which, Environ: fake.environ, OSName: dockerOSName(fake),
		Exists: fake.exists, DesktopExe: win.DockerDesktopExe, Say: fake.say,
		Downloader: fake.download, Launcher: fake.launch,
		Now:   func() time.Time { return time.Unix(int64(clock), 0) },
		Sleep: func(delta time.Duration) { sleeps++; clock += delta.Seconds() },
	}
	deps := win.Deps{ErrorType: func(error) string { return "OSError" }}
	if _, err := win.InstallDocker(deps, opts); err != nil {
		t.Fatalf("install 报错：%v", err)
	}
	if sleeps != 48 {
		t.Errorf("缺省 wait_s 应当由 240 决定轮询 48 次，实际 %d 次（`wait_s=240` 那一档被改过？）", sleeps)
	}
	zero := 0
	opts.WaitS = &zero
	sleeps = 0
	if _, err := win.InstallDocker(deps, opts); err != nil {
		t.Fatalf("install（wait_s=0）报错：%v", err)
	}
	if sleeps != 0 {
		t.Errorf("显式 wait_s=0 必须一次都不等，实际 %d 次", sleeps)
	}
}
