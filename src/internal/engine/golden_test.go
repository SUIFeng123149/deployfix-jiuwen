package engine_test

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/engine"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// `engine` 金标重放（P3 第三块）。
//
// 冻的是**引擎生命周期的四条语义**（`prompt.md` §3.4）：
//
//   - **文件布局**：`$DEPLOYFIX_HOME/engine/{engine.json, token, engine.pid, engine.log}`；
//   - **`engine.json` 的字节形状**：键序（host/port/pid/started_at/version/home）、`indent=2`、
//     末尾换行、**原子写**（`.tmp` → `replace`）、**token 不在里面**；
//   - **幂等 start**（已就绪 → 复用，不换 token 不重启）+ **端口顺延**（8988..8998，
//     每换一个端口都记一行 WARNING 说清为什么）；
//   - **stop** 的次序（SIGTERM → 等待 → SIGKILL）+ 清 `engine.json`/`pid` 而**保留** token/log。
//
// **注入面与 regen.py 一一对应**：假文件系统（读写两面 + `mkdir`/`replace`/`unlink`）、
// 假 `os`（`open`/`write`/`close`/`chmod`，`O_*` 记**符号名**）、假子进程
// （argv + 完整 env + `start_new_session` + `close_fds` + stdout/stderr 目标 + `poll`/
// `terminate`/`kill`/`wait`）、假端口探测、假 HTTP（URL + timeout + trust_env + 请求头）、
// 假 `_pid_alive`/`_cmdline`/`_signal_pid`、假时钟（`monotonic` + `sleep` + `now`）、
// 假 environ、假 `sys`、假 `APP_DIR`、假 `_CHILDREN`、假 logger（**渲染后的整句**）。
//
// `GateEnv` 一律"全空"（闸门全关）—— 金标重放走的是**注入的假件**，生产闸门由
// `assembly_test.go` 的哨兵单测单独钉（别在金标里验闸门）。
func TestGoldenEngine(t *testing.T) {
	// 与 cases.json 对账 —— 改完 cases.json 记得同步改这里；
	// 遍历到多少就该是多少，少一条就是"用例被静默丢掉"。
	const wantCases = 79

	cases, expected, err := golden.Load("engine")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceEngineHome(cases)
	// 允许差异清单必须**逐条写理由**（能改 Go 就别登记差异）。
	if allowed, err := golden.LoadAllowed("engine"); err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	} else if len(allowed) != 0 {
		t.Errorf("engine 域不该有 allowed_differences 条目：%v", allowed)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runEngineCase(t, c)
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenEngine(wantCanon, 1600), shortenEngine(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenEngine(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧：`<LIVE_HOME>` → 固定 home、`<REAL_HOME>` → **跑 regen 那台机器**的真 home，
// 掩码之后两者都变成 `<HOME>`；cases.json 里直接写成字面量的 `/home/tester/...` 同样是那个
// 固定 home。Go 侧把**三者**都换成 `<HOME>`（**键与值都要换** —— 假文件系统的键就是路径本身），
// 于是两侧比的是**掩码之后**的文本（与 `internal/cli/golden_test.go` 的 `maskGolden` 同思路）。
func replaceEngineHome(cases *pyjson.Object) *pyjson.Object {
	return replaceEngineObject(cases, 0)
}

func replaceEngineText(text string) string {
	return strings.NewReplacer(
		"<LIVE_HOME>", "<HOME>",
		"<REAL_HOME>", "<HOME>",
		"/home/tester", "<HOME>",
	).Replace(text)
}

func replaceEngineObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceEngineText(field.Key),
			replaceEngineAny(field.Value, depth+1))
	}
	return out
}

func replaceEngineAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceEngineText(typed)
	case *pyjson.Object:
		return replaceEngineObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceEngineAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 假件 ────────────────────────────────────────────────────────────────────
//
// 字段名与顺序以 regen.py 为准；**Go 侧多记一个字段 = 每条用例都红**。

// goldenVersion 是**参考实现的 `__version__`**（写进 `engine.json` 的 `version`）。
//
// 与 `internal/cli/golden_test.go` 同款：Go 侧没有 `deployfix.__version__` 这个模块级事实源，
// 只能由调用处给。**bump 版本后要重跑 regen 并同步这里**（`start_*` 用例的 `version` 字段
// 就是它）—— 不跑 regen 的话这条会红，正是"金标是版本相关的"这件事的报警。
const goldenVersion = "0.56.55"

// secretToken 是重放侧 token 的值：参考侧是**真生成的随机值**（掩码成 `<SECRET>`），
// Go 侧直接就用 `<SECRET>`（比的是掩码之后的文本 —— **token 绝不进金标**）。
const secretToken = "<SECRET>"

type engineFake struct {
	t      *testing.T
	calls  []any
	files  map[string]string
	dirs   map[string]bool
	open   map[int]*engineHandle
	nextFD int

	env        map[string]string
	http       map[string]int
	pids       map[int]bool
	pidSeq     []bool
	cmdline    map[int]string
	ports      map[int]bool
	spawnCase  map[string]any
	children   *engine.Children
	clock      float64
	now        string
	appDir     string
	executable string
	frozen     bool
}

type engineHandle struct {
	fake   *engineFake
	path   string
	kind   string
	buffer string
}

func (h *engineHandle) Name() string { return h.path }

func (h *engineHandle) Close() error {
	h.fake.files[h.path] = h.fake.files[h.path] + h.buffer
	h.fake.rec("close", h.path)
	return nil
}

// rec 一条调用 = `{op: 参数}` / `{op: [参数, …]}`（与 regen.py 的 `rec` 逐字同形）。
func (f *engineFake) rec(op string, payload ...any) {
	switch len(payload) {
	case 0:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, true)))
	case 1:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, payload[0])))
	default:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, payload)))
	}
}

func (f *engineFake) recorded() []any { return f.calls }

// ── 假文件系统 ──────────────────────────────────────────────────────────────
func (f *engineFake) MkdirAll(path string) error {
	f.rec("mkdir", path, true, true)
	f.dirs[path] = true
	return nil
}

func (f *engineFake) ReadText(path string) (string, error) {
	f.rec("read_text", path)
	text, present := f.files[path]
	if !present {
		return "", errors.New("no such file or directory")
	}
	return text, nil
}

func (f *engineFake) WriteText(path string, text string) error {
	f.rec("write_text", path, text)
	f.files[path] = text
	return nil
}

func (f *engineFake) WriteFileMode(path string, text string, mode uint32) error {
	// 参考实现是 `os.open(...)` + `os.write(...)` + `os.close(...)` 三连 —— 假件照着记三条。
	f.rec("open", path, "O_WRONLY|O_CREAT|O_TRUNC", int(mode))
	f.rec("write", path, text)
	f.rec("close", path)
	f.files[path] = text
	return nil
}

func (f *engineFake) Replace(oldPath string, newPath string) error {
	f.rec("replace", oldPath, newPath)
	f.files[newPath] = f.files[oldPath]
	delete(f.files, oldPath)
	return nil
}

func (f *engineFake) Unlink(path string) error {
	f.rec("unlink", path)
	delete(f.files, path)
	return nil
}

func (f *engineFake) Chmod(path string, mode uint32) error {
	f.rec("chmod", path, int(mode))
	return nil
}

func (f *engineFake) OpenAppend(path string, mode uint32) (engine.File, error) {
	f.rec("open", path, "O_WRONLY|O_CREAT|O_APPEND", int(mode))
	return &engineHandle{fake: f, path: path, kind: "append"}, nil
}

func (f *engineFake) OpenDevNull() (engine.File, error) {
	f.rec("open", "/dev/null", "O_WRONLY", 511)
	return &engineHandle{fake: f, path: "/dev/null"}, nil
}

// ── 假路径词法 ──────────────────────────────────────────────────────────────
func (f *engineFake) paths() *engine.Paths {
	join := func(base string, part string) string {
		if strings.HasSuffix(base, "/") {
			return base + part
		}
		return base + "/" + part
	}
	return &engine.Paths{
		Join:    join,
		JoinAll: func(parts ...string) string { return strings.Join(parts, "/") },
		Parent: func(path string) string {
			index := strings.LastIndex(path, "/")
			if index < 0 {
				return path
			}
			return path[:index]
		},
		Name: func(path string) string {
			index := strings.LastIndex(path, "/")
			if index < 0 {
				return path
			}
			return path[index+1:]
		},
		ExpandUser: func(path string) string { return path },
	}
}

// ── 假原语（端口 / HTTP / 进程 / 信号 / 时钟）────────────────────────────────
func (f *engineFake) portFree(host string, port int) bool {
	f.rec("port_free", host, port)
	free, present := f.ports[port]
	if !present {
		return true
	}
	return free
}

func (f *engineFake) httpGet(url string, timeout float64, trustEnv bool,
	headers map[string]string) (int, error) {
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	pairs := []any{}
	for _, key := range keys {
		pairs = append(pairs, key+": "+headers[key])
	}
	f.rec("get", url, timeout, trustEnv, pairs)
	code, present := f.http[url]
	if !present {
		return 0, errors.New("connection refused")
	}
	return code, nil
}

func (f *engineFake) pidAlive(pid int) bool {
	f.rec("pid_alive", pid)
	if len(f.pidSeq) > 0 {
		value := f.pidSeq[0]
		f.pidSeq = f.pidSeq[1:]
		return value
	}
	return f.pids[pid]
}

func (f *engineFake) cmdlineOf(pid int) string {
	f.rec("cmdline", pid)
	return f.cmdline[pid]
}

func (f *engineFake) sendSignal(pid int, sig int) { f.rec("signal_pid", pid, sig) }

func (f *engineFake) monotonic() float64 {
	f.rec("monotonic", f.clock)
	return f.clock
}

func (f *engineFake) sleep(seconds float64) {
	f.rec("sleep", seconds)
	f.clock += seconds
}

// fakeChild 是假 `Popen` 的句柄（`poll` / `terminate` / `kill` / `wait` 全进 `calls`）。
type fakeChild struct {
	fake   *engineFake
	pid    int
	script map[string]any
}

func (p *fakeChild) PID() int { return p.pid }

func (p *fakeChild) Poll() (int, bool) {
	p.fake.rec("poll", p.pid)
	exit, present := p.script["poll_exit"]
	if !present || exit == nil {
		return 0, false
	}
	return boolInt(exit), true
}

func (p *fakeChild) Terminate() error {
	p.fake.rec("terminate", p.pid)
	return nil
}

func (p *fakeChild) Kill() error {
	p.fake.rec("kill", p.pid)
	return nil
}

func (p *fakeChild) Wait(timeoutSeconds float64) error {
	p.fake.rec("wait", p.pid, timeoutSeconds)
	if truthyAny(p.script["wait_timeout"]) {
		return engine.ErrProcessTimeout
	}
	return nil
}

func (f *engineFake) spawn(cmd []string, env map[string]string, stdout engine.File,
	stderr engine.File, opts engine.SpawnOptions) (engine.Process, error) {
	argv := make([]any, 0, len(cmd))
	for _, item := range cmd {
		argv = append(argv, item)
	}
	f.rec("popen", argv, envPairs(env), opts.StartNewSession, opts.CloseFDs,
		stdout.Name(), stderr.Name())
	if truthyAny(f.spawnCase["fail"]) {
		return nil, errors.New("Permission denied")
	}
	pid := 4242
	if value, present := f.spawnCase["pid"]; present {
		pid = boolInt(value)
	}
	return &fakeChild{fake: f, pid: pid, script: f.spawnCase}, nil
}

func envPairs(env map[string]string) []any {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]any, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+env[key])
	}
	return out
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────
func runEngineCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake, deps := newEngineFake(t, c)
	config := caseConfig(c)
	switch fn := golden.Str(c, "fn"); fn {
	case "constants":
		// 常量表不碰机器 → `calls` 必须为空表（与 regen 侧 `_c_constants` 对齐）。
		return engineRow(fake, constantsEngine())

	case "paths":
		return engineRow(fake, pyjson.NewObjectFrom(
			pyjson.F("app_dir", deps.DataRoot(config)),
			pyjson.F("engine_dir", deps.EngineDir(config)),
			pyjson.F("token", deps.TokenPath(config)),
			pyjson.F("log", deps.LogPath(config)),
			pyjson.F("pid", deps.PIDPath(config)),
			pyjson.F("info", deps.InfoPath(config))))

	case "base_url":
		return engineRow(fake, pyjson.NewObjectFrom(
			pyjson.F("base_url", engineInfoFrom(c).BaseURL())))

	case "as_dict":
		return engineRow(fake, engineInfoFrom(c).AsDict())

	case "write_token":
		token, err := deps.WriteToken(config)
		if err != nil {
			return engineErrRow(fake)
		}
		return engineRow(fake, token)

	case "read_token":
		token, present := deps.ReadToken(config)
		if !present {
			return engineRow(fake, nil)
		}
		return engineRow(fake, token)

	case "read_info":
		return engineRow(fake, infoOrNil(deps.ReadInfo(config)))

	case "write_info":
		if err := deps.WriteInfo(config, engineInfoFrom(c)); err != nil {
			return engineErrRow(fake)
		}
		return engineRow(fake, nil)

	case "cleanup":
		deps.CleanupFiles(config)
		return engineRow(fake, nil)

	case "log_tail":
		limit := 2000
		if golden.Has(c, "limit") {
			limit = int(golden.Int(c, "limit"))
		}
		return engineRow(fake, deps.LogTail(config, limit))

	case "occupant_note":
		port := int(golden.Int(c, "port"))
		return engineRow(fake, deps.OccupantNote(port, optionalInfo(c)))

	case "pick_port":
		host := "127.0.0.1"
		if golden.Has(c, "host") {
			host = golden.Str(c, "host")
		}
		port := 0
		if golden.Has(c, "port") {
			port = int(golden.Int(c, "port"))
		}
		chosen, err := deps.PickPort(host, port, config)
		if err != nil {
			return engineErrRow(fake)
		}
		return engineRow(fake, chosen)

	case "ready_reason":
		return engineRow(fake, deps.ReadyReason(engineInfoFrom(c), engine.ReadyTimeoutS))

	case "is_alive":
		return engineRow(fake, deps.IsAlive(engineInfoFrom(c), engine.ReadyTimeoutS))

	case "status":
		return engineRow(fake, infoOrNil(deps.Status(config)))

	case "self_command":
		host := "127.0.0.1"
		if golden.Has(c, "host") {
			host = golden.Str(c, "host")
		}
		port := 8988
		if golden.Has(c, "port") {
			port = int(golden.Int(c, "port"))
		}
		argv := []any{}
		for _, item := range deps.SelfCommand(host, port) {
			argv = append(argv, item)
		}
		return engineRow(fake, argv)

	case "start":
		info, err := deps.Start(config, startOptions(c))
		if err != nil {
			return engineErrRow(fake)
		}
		return engineRow(fake, infoOrNil(info))

	case "stop":
		stopped, err := deps.Stop(config, stopOptions(c))
		if err != nil {
			return engineErrRow(fake)
		}
		return engineRow(fake, stopped)

	case "serve":
		host := "127.0.0.1"
		if golden.Has(c, "host") {
			host = golden.Str(c, "host")
		}
		port := 8988
		if golden.Has(c, "port") {
			port = int(golden.Int(c, "port"))
		}
		if err := deps.Serve(host, port); err != nil {
			return engineErrRow(fake)
		}
		return engineRow(fake, nil)

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

func engineRow(fake *engineFake, result any) *pyjson.Object {
	calls := fake.recorded()
	if calls == nil {
		calls = []any{} // 空表是 `[]`，不是 `null`（与 regen.py 的 `calls` 对齐）
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", calls))
}

func engineErrRow(fake *engineFake) *pyjson.Object {
	return engineRow(fake, pyjson.NewObjectFrom(pyjson.F("error", "<EXC>")))
}

// constantsEngine 走**生产的那一份**常量表（测试不许自己造一张表 ——
// 那样测的是"测试自己的表"，生产改错了也照样绿）。
func constantsEngine() *pyjson.Object { return engine.Constants() }

// ── 用例 → 假件 ─────────────────────────────────────────────────────────────
func newEngineFake(t *testing.T, c *pyjson.Object) (*engineFake, engine.Deps) {
	t.Helper()
	fake := &engineFake{
		t: t, files: map[string]string{}, dirs: map[string]bool{}, open: map[int]*engineHandle{},
		env: map[string]string{"PATH": "/usr/bin"}, http: map[string]int{},
		pids: map[int]bool{}, cmdline: map[int]string{}, ports: map[int]bool{},
		children: engine.NewChildren(), appDir: "<HOME>/.deployfix",
		executable: "/usr/bin/python3", now: "2026-01-02T03:04:05Z",
	}
	if fs := golden.Obj(golden.Value(c, "fs")); fs != nil {
		if files := golden.Obj(golden.Value(fs, "files")); files != nil {
			for _, field := range files.Fields() {
				fake.files[field.Key] = replaceEngineText(
					strings.ReplaceAll(pytext(field.Value), "<TOKEN>", secretToken))
			}
		}
		for _, item := range golden.Arr(fs, "dirs") {
			fake.dirs[pytext(item)] = true
		}
	}
	if env := golden.Obj(golden.Value(c, "env")); env != nil {
		fake.env = map[string]string{}
		for _, field := range env.Fields() {
			fake.env[field.Key] = pytext(field.Value)
		}
	}
	if table := golden.Obj(golden.Value(c, "http")); table != nil {
		for _, field := range table.Fields() {
			fake.http[replaceEngineText(field.Key)] = int(numberInt(field.Value))
		}
	}
	if table := golden.Obj(golden.Value(c, "pids")); table != nil {
		for _, field := range table.Fields() {
			key, err := strconv.Atoi(field.Key)
			if err != nil {
				t.Fatalf("pids 的键不是数字：%q", field.Key)
			}
			fake.pids[key] = truthyAny(field.Value)
		}
	}
	for _, item := range golden.Arr(c, "pids_seq") {
		fake.pidSeq = append(fake.pidSeq, truthyAny(item))
	}
	if table := golden.Obj(golden.Value(c, "cmdline")); table != nil {
		for _, field := range table.Fields() {
			key, err := strconv.Atoi(field.Key)
			if err != nil {
				t.Fatalf("cmdline 的键不是数字：%q", field.Key)
			}
			fake.cmdline[key] = pytext(field.Value)
		}
	}
	if table := golden.Obj(golden.Value(c, "ports")); table != nil {
		for _, field := range table.Fields() {
			key, err := strconv.Atoi(field.Key)
			if err != nil {
				t.Fatalf("ports 的键不是数字：%q", field.Key)
			}
			fake.ports[key] = truthyAny(field.Value)
		}
	}
	fake.spawnCase = map[string]any{}
	if spawn := golden.Obj(golden.Value(c, "spawn")); spawn != nil {
		for _, field := range spawn.Fields() {
			fake.spawnCase[field.Key] = field.Value
		}
	}
	if table := golden.Obj(golden.Value(c, "children")); table != nil {
		for _, field := range table.Fields() {
			key, err := strconv.Atoi(field.Key)
			if err != nil {
				t.Fatalf("children 的键不是数字：%q", field.Key)
			}
			script := map[string]any{}
			if spec := golden.Obj(field.Value); spec != nil {
				for _, item := range spec.Fields() {
					script[item.Key] = item.Value
				}
			}
			fake.children.Put(key, &fakeChild{fake: fake, pid: key, script: script})
		}
	}
	if golden.Has(c, "monotonic") {
		fake.clock = numberFloat(golden.Value(c, "monotonic"))
	}
	if golden.Has(c, "now") {
		fake.now = golden.Str(c, "now")
	}
	if golden.Has(c, "app_dir") {
		fake.appDir = golden.Str(c, "app_dir")
	}
	if sys := golden.Obj(golden.Value(c, "sys")); sys != nil {
		if golden.Has(sys, "executable") {
			fake.executable = golden.Str(sys, "executable")
		}
		if golden.Has(sys, "frozen") {
			fake.frozen = golden.Bool(sys, "frozen")
		}
	}

	deps := engine.Deps{
		Version:    goldenVersion,
		FS:         fake,
		Paths:      fake.paths(),
		Spawn:      fake.spawn,
		PortFree:   fake.portFree,
		PortDenied: func(string, int) bool { return false },
		PortRanges: func() ([]engine.PortRange, error) { return nil, nil },
		HTTPGet:    fake.httpGet,
		PidAlive:   fake.pidAlive,
		Cmdline:    fake.cmdlineOf,
		Signals: &engine.Signals{
			Graceful: func() int { return 15 },
			Force:    func() int { return 9 },
			Send:     fake.sendSignal,
		},
		TokenHex: func(nbytes int) string {
			fake.rec("token_hex", nbytes)
			return secretToken
		},
		Clock: &engine.Clock{
			NowISO: func() string {
				fake.rec("now", fake.now)
				return fake.now
			},
			Monotonic: fake.monotonic,
			Sleep:     fake.sleep,
		},
		Environ:             func() map[string]string { return copyStringMap(fake.env) },
		Executable:          func() string { return fake.executable },
		Frozen:              func() bool { return fake.frozen },
		AppDir:              func() string { return fake.appDir },
		BootstrapHome:       func() { fake.rec("bootstrap_home") },
		EnsureHiddenConsole: func() { fake.rec("ensure_hidden_console") },
		Warn:                func(text string) { fake.rec("warning", text) },
		CreateApp: func() (any, error) {
			fake.rec("create_app")
			return "<app>", nil
		},
		RunApp: func(app any, host string, port int) error {
			fake.rec("uvicorn_run", "<app>", host, port, "info")
			return nil
		},
		Children: fake.children,
		// **闸门全开**：金标重放走的是**注入的假件**（`GateEnv` 是生产装配的一部分，
		// 它的判据由 `assembly_test.go` 的哨兵单测单独钉 —— 别在金标里验闸门）。
		GateEnv: func(string) string { return "1" },
	}
	return fake, deps
}

func caseConfig(c *pyjson.Object) map[string]any {
	raw, present := c.Get("config")
	if !present {
		return nil
	}
	obj, ok := raw.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := map[string]any{}
	for _, field := range obj.Fields() {
		value := field.Value
		if nested, ok := value.(*pyjson.Object); ok {
			inner := map[string]any{}
			for _, item := range nested.Fields() {
				inner[item.Key] = item.Value
			}
			out[field.Key] = inner
			continue
		}
		out[field.Key] = value
	}
	return out
}

func optionalInfo(c *pyjson.Object) *engine.Info {
	if !golden.Has(c, "info") {
		return nil
	}
	return engineInfoFrom(c)
}

// engineInfoFrom 按 regen.py 的 `info_from()` 逐字段还原（默认值**逐字对齐**）。
func engineInfoFrom(c *pyjson.Object) *engine.Info {
	spec := golden.Obj(golden.Value(c, "info"))
	info := &engine.Info{
		Host: "127.0.0.1", Port: 8988, Pid: 4242, Token: "",
		StartedAt: "2026-01-02T03:04:05Z", Version: "9.9.9",
		Home: "<HOME>/.deployfix",
	}
	if spec == nil {
		return info
	}
	if golden.Has(spec, "host") {
		info.Host = golden.Str(spec, "host")
	}
	if golden.Has(spec, "port") {
		info.Port = int(golden.Int(spec, "port"))
	}
	if golden.Has(spec, "pid") {
		info.Pid = int(golden.Int(spec, "pid"))
	}
	if golden.Has(spec, "token") {
		info.Token = strings.ReplaceAll(golden.Str(spec, "token"), "<TOKEN>", secretToken)
	}
	if golden.Has(spec, "started_at") {
		info.StartedAt = golden.Str(spec, "started_at")
	}
	if golden.Has(spec, "version") {
		info.Version = golden.Str(spec, "version")
	}
	if golden.Has(spec, "home") {
		info.Home = golden.Str(spec, "home")
	}
	return info
}

func infoOrNil(info *engine.Info) any {
	if info == nil {
		return nil
	}
	return info.AsDict()
}

func startOptions(c *pyjson.Object) engine.StartOptions {
	options := engine.StartOptions{Host: "127.0.0.1", Port: 0}
	args := golden.Obj(golden.Value(c, "args"))
	if args == nil {
		return options
	}
	if golden.Has(args, "host") {
		options.Host = golden.Str(args, "host")
	}
	if golden.Has(args, "port") {
		options.Port = int(golden.Int(args, "port"))
	}
	if golden.Has(args, "wait_s") {
		value := numberFloat(golden.Value(args, "wait_s"))
		options.WaitS = &value
	}
	if golden.Has(args, "log") {
		value := golden.Bool(args, "log")
		options.Log = &value
	}
	return options
}

func stopOptions(c *pyjson.Object) engine.StopOptions {
	options := engine.StopOptions{}
	args := golden.Obj(golden.Value(c, "args"))
	if args != nil && golden.Has(args, "timeout") {
		value := numberFloat(golden.Value(args, "timeout"))
		options.Timeout = &value
	}
	return options
}

// ── 值转换小工具 ────────────────────────────────────────────────────────────
func truthyAny(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	}
	return numberFloat(value) != 0
}

func boolInt(value any) int { return int(numberFloat(value)) }

func numberInt(value any) int { return int(numberFloat(value)) }

func numberFloat(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case string:
		parsed, _ := strconv.ParseFloat(typed, 64)
		return parsed
	}
	if literal, ok := value.(interface{ Float64() (float64, error) }); ok {
		parsed, err := literal.Float64()
		if err == nil {
			return parsed
		}
	}
	if text, ok := value.(interface{ String() string }); ok {
		parsed, _ := strconv.ParseFloat(text.String(), 64)
		return parsed
	}
	return 0
}

func pytext(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	if text, ok := value.(interface{ String() string }); ok {
		return text.String()
	}
	return ""
}

func copyStringMap(source map[string]string) map[string]string {
	out := make(map[string]string, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}
