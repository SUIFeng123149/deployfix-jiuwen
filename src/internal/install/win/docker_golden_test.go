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

// `dockersetup` 金标重放（P4 第八块：`docker_setup.py` 242 行迁完）。
//
// 冻的是：`detect_docker` 十格返回值的**值与次序**、`is_admin` 的
// **`net session` 退出码 == 0** 口径、`plan_docker` 三档与文案、`install_docker` 五条出口
// （reuse / blocked / winget / 下载+安装 / 等待）的**结果 dict**与**逐字进度文本**、
// 四个口径常量。
//
// **注入面与 `testdata/golden/dockersetup/regen.py` 一一对应**：假 runner（argv + timeout）、
// 假 `which` / `environ` / `DOCKER_DESKTOP_EXE.exists()`、假下载器（url + 落地路径）、
// 假启动器、假 `say`。**一次真子进程、一次真连接、一次真写盘、一次真弹窗都没有**。
//
// **两处不进金标、由单测/验收单独钉**（见 `docker_assembly_test.go`）：
//
//	① **键序**：`render()` 用 `sort_keys=True`、`CanonicalString` 也按键排序 ⇒ 值级金标
//	   **看不见顺序**（§10.4 第 2 条）。顺序由 `TestDockerResultKeyOrderMatchesReference` 用
//	   **保序**序列化逐条钉住（数组里的 `calls` 次序仍然被金标冻着，那一半没有缺口）。
//	② **`wait_s` 缺省 240 那一档**：本域全部用例显式给 `wait_s`（否则一次金标要跑 48 轮探测）
//	   ⇒ 由 `TestInstallDockerWaitDefaultIsTwoForty` 单独钉（`go-lessons.md` 第 223 条）。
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

	// `constants` 那一组不在上面五个分组里（`cases.json` 只有 `cases` 那一份 —— 同 `ask`
	// 的 `constants` 先例）：单独对一次账。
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

// ── 假件（照抄 regen.py 的注入面；**多记一个字段 = 每条用例都红**）──────────────

// dockerFake 是一条用例里的机器面：状态是**一份共享的 map**（`_after_install` 会改它 ——
// "装完那一刻机器就变了"，与 `regen.py` 的 `_after_install` 逐条对位）。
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

// dockerCaseState 把 `cases.json` 的 `state` 抽成一份 map（**浅拷一层**：
// `environ` 那一格要能按名字取）。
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

// dockerOSName 复刻 `os.name`（用例里的 `os_name`；缺省 `posix`，与 regen 侧一致）。
func dockerOSName(fake *dockerFake) func() string {
	name := fake.str("os_name")
	if name == "" {
		name = "posix"
	}
	return func() string { return name }
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH 一一对应）────────────────────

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
	// `dockersetup` 的 `Deps` 只用到 `ErrorType` 一格（其余机器面全在 `opts` 里 ——
	// 这正是"参考实现把什么当参数传进来"的对位）。`OSError` 是参考实现真正会给出的类名。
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

// ── 两处"金标盖不到"的判据（单测单独钉，见文件头）──────────────────────────

// TestDockerResultKeyOrderMatchesReference 复刻参考实现里那几个 **dict 字面量/update 的次序**。
//
// 为什么必须单独钉（§10.4 第 2 条）：`expected.json` 由 `json.dumps(sort_keys=True)` 生成、
// Go 侧比对又走 `CanonicalString`（同样按键排序）⇒ **值级金标看不见顺序**。
// 这里的期望值逐条抄自 `src/deployfix/docker_setup.py`：
//
//	detect_docker   return 字面量：docker / compose / desktop / service / engine_ok /
//	                engine_version / engine_note / winget / localappdata / installed
//	plan_docker     三处 return 字面量：need_ask / kind / state / blocked / message
//	install_docker  `{"action", "before", "ok", "steps"}` 起步，`.update(...)` 已在的键留在
//	                原位、新键追加；`steps` / `reboot_required` / `start_error` / `after` /
//	                `reason` / `needs_admin` 按分支追加（下面断言 `reuse` 与 `blocked` 两条）
func TestDockerResultKeyOrderMatchesReference(t *testing.T) {
	// ⚠ v0.56.63（用户第 1 条）之后，`blocked` 只拦「**未装** + 非管理员」——
	// "已装未跑 + 非管理员"改成**真的去启动它**（见 `docker_admin_gate_test.go`）。
	// 所以这一条要用"没装"的形状才走得到 blocked 分支（否则会掉进等待窗口，
	// 而且不再有 `needs_admin` 那一格）。键序期望值一个字没改。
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

	// `engine_ok` 为假 ⇒ 走 blocked（`admin` 为假）。**键序 = 参考实现的 update 次序**。
	result, err := win.InstallDocker(deps, opts)
	if err != nil {
		t.Fatalf("install 报错：%v", err)
	}
	wantBlocked := []string{"action", "before", "ok", "steps", "needs_admin", "reason"}
	if got := keyOrder(result); strings.Join(got, ",") != strings.Join(wantBlocked, ",") {
		t.Errorf("install（blocked）的键序与参考实现不一致\n  want %v\n  got  %v", wantBlocked, got)
	}
}

// keyOrder 用**保序**序列化取键序（`CanonicalString` 会按键排序，判不出顺序）。
func keyOrder(object *pyjson.Object) []string {
	out := []string{}
	for _, field := range object.Fields() {
		out = append(out, field.Key)
	}
	return out
}

// TestInstallDockerWaitDefaultIsTwoForty `wait_s` 的**缺省那一档**（`go-lessons.md` 第 223 条）。
//
// 参考实现的签名是 `install_docker(..., wait_s=240)`：**不传**就是 240。金标里每条用例都
// 显式给了 `wait_s`（否则一次要跑 48 轮探测）⇒ 把 240 改成别的数，金标**一声不响**。
// 这里用一个"数 sleep 次数"的假时钟直接钉：240s ⇒ 48 次轮询（每次 5s）。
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
	// 显式 `wait_s=0`（**不是**"没给"）⇒ 一次都不等 —— 两档必须分得开。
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
