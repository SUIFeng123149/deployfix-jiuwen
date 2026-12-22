package win_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/install"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/pyjson"
)

// `wininstall` 金标重放（P4 第五块）。
//
// 冻的是：ARP 八个值的键名 / 类型 / 正文与写入次序、静默参数表的顺序扫描语义、
// 内嵌产物的两条认法（命名优先 + `DeployFix.exe` 确认）、引擎包的版本倒序、
// 产物版本的三步取法、winget 三件套的逐字节正文与微软校验器的判定、
// 安装根环境变量、结果 JSON 的写盘字节、装完前置检查的四项文案、
// 安装编排的十个键与进度文案、安装向导的每一句提示语、14 项口径常量。
//
// **注入面与 `testdata/golden/wininstall/regen.py` 一一对应**：假文件系统（读写两面 +
// 一层 glob 排序 + 递归 rglob 声明序）、假 zip（条目名 / 单条内容 / extractall）、
// 假子进程（argv + timeout + env 三字段平铺）、假注册表（create / set / delete 三件事）、
// 假 `client_installer` / `docker_setup` / `artifacts` / `bundled_engine_zip`、
// 假 `which` / `mkdtemp` / `os.name` / `environ` / `_MEIPASS`。
// `GateEnv` 一律"全开"—— 金标重放走的是**注入的假件**，生产闸门由 `assembly_test.go`
// 的哨兵单测单独钉（别在金标里验闸门）。
func TestGoldenWininstall(t *testing.T) {
	const wantCases = 91

	cases, expected, err := golden.Load("wininstall")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceWininstallHome(cases)
	allowed, err := golden.LoadAllowed("wininstall")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(cval(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range carr(cases, "cases") {
		c := golden.Obj(raw)
		id := cstr(c, "id")
		want := golden.Obj(cval(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runWininstallCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenWininstall(wantCanon, 1600), shortenWininstall(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

// ── 取值守卫 ────────────────────────────────────────────────────────────────
//
// `golden.Value/Arr/Str/Bool/Has` 直接在 **nil 对象**上取字段会 panic，而这一域的用例是
// "按需给字段"的（没有 `fs` / 没有 `docker` 都是常态）。这一层薄封装把"字段缺了"与
// "整块缺了"折成同一个答案（空值），**不放宽任何断言**：真值仍然只能来自 `cases.json`。

func cval(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	return golden.Value(obj, key)
}

func carr(obj *pyjson.Object, key string) []any {
	if obj == nil {
		return nil
	}
	return golden.Arr(obj, key)
}

func cstr(obj *pyjson.Object, key string) string {
	if obj == nil {
		return ""
	}
	return golden.Str(obj, key)
}

func cbool(obj *pyjson.Object, key string) bool {
	if obj == nil {
		return false
	}
	return golden.Bool(obj, key)
}

func chas(obj *pyjson.Object, key string) bool {
	if obj == nil {
		return false
	}
	return golden.Has(obj, key)
}

func clist(obj *pyjson.Object, key string) []string {
	if obj == nil {
		return nil
	}
	return golden.StrList(obj, key)
}

func shortenWininstall(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧：`<LIVE_HOME>` → 固定 home、`<REAL_HOME>` → **跑 regen 那台机器**的真 home，
// 掩码之后两者都变成 `<HOME>`。Go 侧把两个占位符都换成 `<HOME>`（**键与值都要换** ——
// 假文件系统的键就是路径本身），于是两侧比的是**掩码之后**的文本。
func replaceWininstallHome(cases *pyjson.Object) *pyjson.Object {
	return replaceWininstallObject(cases, 0)
}

func replaceWininstallText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
}

func replaceWininstallObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceWininstallText(field.Key),
			replaceWininstallAny(field.Value, depth+1))
	}
	return out
}

func replaceWininstallAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceWininstallText(typed)
	case *pyjson.Object:
		return replaceWininstallObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceWininstallAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 假件 ────────────────────────────────────────────────────────────────────
//
// 字段名与形状**逐条照抄** `regen.py` 的注入面：Go 侧多记一个字段 = 每条用例都红。

// winTypedError 复刻"注入的假件抛出的那一类异常"：Go 的 `error` 没有类名，
// 所以由假件把**参考实现真正会给出的类名**一起带过来（`ErrorType` 缝读它）。
type winTypedError struct {
	name string
	msg  string
}

func (e *winTypedError) Error() string { return e.msg }

type winZipSpec struct {
	names   []string
	read    map[string]string
	extract map[string]string
}

type winFake struct {
	files map[string]string
	dirs  map[string]bool
	glob  map[string][]string
	rglob map[string][]string
	zips  map[string]winZipSpec
	runs  map[string]*pyjson.Object
	which map[string]string

	env      map[string]string
	osName   string
	home     string
	embed    string
	mkdtemps []string

	registry   *pyjson.Object
	client     *pyjson.Object
	docker     *pyjson.Object
	artifacts  map[string][]string
	copies     map[string]string
	asks       []string
	winregNone bool

	calls []*pyjson.Object
}

func (f *winFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *winFake) rec1(op string, value any) {
	f.record(pyjson.F(op, value))
}

func (f *winFake) recN(op string, values ...any) {
	f.record(pyjson.F(op, values))
}

func (f *winFake) callsAny() []any {
	out := make([]any, 0, len(f.calls))
	for _, item := range f.calls {
		out = append(out, item)
	}
	return out
}

// deps 组装一份"全部走假件"的注入面（金标重放永远走这一份）。
func (f *winFake) deps() win.Deps {
	return win.Deps{
		FS:                f,
		ZIP:               f,
		Run:               f.run,
		SetRegistryValues: f.setRegistryValues,
		DeleteRegistryKey: f.deleteRegistryKey,
		WinregAvailable:   f.winregAvailable,
		Which:             f.whichTool,
		Environ:           f.environ,
		OSName:            func() string { return f.osName },
		HomeDir:           func() string { return f.home },
		EmbeddedBase:      func() string { return f.embed },
		Mkdtemp:           f.mkdtemp,
		ExtractZip:        f.extractZip,
		ClientInstall:     f.clientInstall,
		ClientStatus:      f.clientStatus,
		ClientUninstall:   f.clientUninstall,
		ClientDefaultRoot: f.clientDefaultRoot,
		FindArtifacts:     f.findArtifacts,
		DockerPlan: func() (*pyjson.Object, error) {
			return f.dockerCall("docker_plan", "plan", "plan_error", "_FakeRuntimeError")
		},
		DockerDetect: func() (*pyjson.Object, error) {
			return f.dockerCall("docker_detect", "detect", "detect_error", "_FakeDetectError")
		},
		DockerInstall: func(func(string)) (*pyjson.Object, error) {
			return f.dockerCall("docker_install", "install", "install_error", "_FakeRuntimeError")
		},
		ErrorType: f.errorType,
		GateEnv:   func(string) string { return "1" },
	}
}

// ── 子进程 ─────────────────────────────────────────────────────────────────

func (f *winFake) run(argv []string, options install.RunOptions) (*install.RunResult, error) {
	var timeout any
	if options.TimeoutSeconds > 0 {
		timeout = options.TimeoutSeconds
	}
	var env any
	if len(options.Env) > 0 {
		env = stringsAny(options.Env)
	}
	f.record(pyjson.F("run", stringsAny(argv)), pyjson.F("timeout", timeout), pyjson.F("env", env))
	row := f.runs[strings.Join(argv, " ")]
	if row == nil {
		row = pyjson.NewObject()
	}
	return &install.RunResult{
		Code:   int(golden.Int(row, "rc")),
		Stdout: cstr(row, "stdout"),
		Stderr: cstr(row, "stderr"),
	}, nil
}

func stringsAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// ── 注册表 ─────────────────────────────────────────────────────────────────

func (f *winFake) setRegistryValues(hive string, key string, values []win.RegistryValue) error {
	f.recN("create_registry_key", hive, key)
	if msg := cstr(f.registry, "create_error"); msg != "" {
		return &winTypedError{name: "_FakeOSError", msg: msg}
	}
	errorMsg := cstr(f.registry, "set_error")
	errorIndex := -1
	if chas(f.registry, "set_error_index") {
		errorIndex = int(golden.Int(f.registry, "set_error_index"))
	}
	for index, value := range values {
		if errorMsg != "" && index == errorIndex {
			return &winTypedError{name: "_FakeOSError", msg: errorMsg}
		}
		var payload any = value.Text
		if value.Kind == win.RegistryKindDWORD {
			payload = value.Number
		}
		f.recN("set_registry_value", value.Name, value.Kind, payload)
	}
	return nil
}

func (f *winFake) deleteRegistryKey(hive string, key string) error {
	if cbool(f.registry, "delete_notfound") {
		return win.ErrRegistryKeyNotFound
	}
	if msg := cstr(f.registry, "delete_error"); msg != "" {
		return &winTypedError{name: "_FakeOSError", msg: msg}
	}
	f.recN("delete_registry_key", hive, key)
	return nil
}

func (f *winFake) winregAvailable() error {
	if f.winregNone {
		return errors.New("import of winreg halted; None in sys.modules")
	}
	return nil
}

func (f *winFake) errorType(err error) string {
	var typed *winTypedError
	if errors.As(err, &typed) {
		return typed.name
	}
	if err == nil {
		return ""
	}
	return "Error"
}

// ── 其它注入点 ─────────────────────────────────────────────────────────────

func (f *winFake) whichTool(name string) string {
	f.rec1("which", name)
	return f.which[name]
}

func (f *winFake) environ(name string) string { return f.env[name] }

func (f *winFake) mkdtemp(prefix string) (string, error) {
	f.rec1("mkdtemp", prefix)
	if len(f.mkdtemps) == 0 {
		return "", errors.New("用例没有声明 mkdtemp 的返回路径")
	}
	dir := f.mkdtemps[0]
	f.mkdtemps = f.mkdtemps[1:]
	return dir, nil
}

func (f *winFake) extractZip(archive string, target string) error {
	spec, ok := f.zips[archive]
	if !ok {
		return os.ErrNotExist
	}
	f.rec1("zip", archive)
	f.recN("extractzip", archive, target)
	for rel, text := range spec.extract {
		f.files[target+"/"+strings.TrimLeft(rel, "/")] = text
	}
	return nil
}

func (f *winFake) clientInstall(source string, opts install.ClientInstallOptions) (*install.ClientInstallResult, error) {
	// 参考实现那一句是 `root=plan_root or None` —— 空串在两侧都是"用默认根"。
	var root any
	if opts.Root != "" {
		root = opts.Root
	}
	f.recN("client_install", source, root, opts.Force, opts.Shortcut, opts.Verify,
		opts.Timeout, opts.KeepRoot)
	if msg := cstr(f.client, "install_error"); msg != "" {
		return nil, &winTypedError{name: "_FakeRuntimeError", msg: msg}
	}
	actual := opts.Root
	if actual == "" {
		actual = cstr(f.client, "root")
	}
	return &install.ClientInstallResult{Root: actual}, nil
}

func (f *winFake) clientStatus(root string) *pyjson.Object {
	f.rec1("client_status", root)
	status := golden.Obj(cval(f.client, "status"))
	if status == nil {
		return pyjson.NewObjectFrom(pyjson.F("root", root), pyjson.F("installed", false))
	}
	return status
}

func (f *winFake) clientUninstall(opts install.ClientUninstallOptions) (*pyjson.Object, error) {
	f.recN("client_uninstall", opts.Root, opts.Purge)
	value := golden.Obj(cval(f.client, "uninstall"))
	if value == nil {
		return pyjson.NewObjectFrom(pyjson.F("removed", true)), nil
	}
	return value, nil
}

// clientDefaultRoot 复刻 `ci.default_root()` —— 参考实现那里**没有传参**
// （`platform_name=None`），所以这条缝的 `calls` 恒为 `null`（参数不进契约）。
func (f *winFake) clientDefaultRoot(string) string {
	f.rec1("client_default_root", nil)
	found := cstr(f.client, "default_root")
	if found == "" {
		return "<HOME>/AppData/Local/DeployFix"
	}
	return found
}

func (f *winFake) findArtifacts(kind string, root string, version string) ([]string, error) {
	f.recN("find_artifacts", kind, root)
	return append([]string{}, f.artifacts[root]...), nil
}

func (f *winFake) dockerCall(recordKey string, valueKey string, errorKey string, errorName string) (*pyjson.Object, error) {
	f.rec1(recordKey, true)
	if msg := cstr(f.docker, errorKey); msg != "" {
		return nil, &winTypedError{name: errorName, msg: msg}
	}
	value := golden.Obj(cval(f.docker, valueKey))
	if value != nil {
		return value, nil
	}
	switch valueKey {
	case "plan":
		return pyjson.NewObjectFrom(pyjson.F("kind", "ready"), pyjson.F("message", "已就绪"),
			pyjson.F("blocked", false)), nil
	case "detect":
		return pyjson.NewObjectFrom(pyjson.F("installed", false), pyjson.F("engine_ok", false)), nil
	}
	return pyjson.NewObjectFrom(pyjson.F("ok", true)), nil
}

func (f *winFake) say(text string) { f.rec1("say", text) }

func (f *winFake) ask(prompt string) (string, error) {
	f.rec1("ask", prompt)
	if len(f.asks) == 0 {
		return "", errors.New("EOFError")
	}
	answer := f.asks[0]
	f.asks = f.asks[1:]
	return answer, nil
}

// ── FileSystem ─────────────────────────────────────────────────────────────

func (f *winFake) IsFile(path string) bool {
	f.rec1("is_file", path)
	_, ok := f.files[path]
	return ok
}

func (f *winFake) IsDir(path string) bool {
	f.rec1("is_dir", path)
	return f.dirs[path]
}

func (f *winFake) Exists(path string) bool {
	f.rec1("exists", path)
	if _, ok := f.files[path]; ok {
		return true
	}
	return f.dirs[path]
}

func (f *winFake) StatSize(path string) (int64, bool) {
	f.rec1("stat", path)
	if text, ok := f.files[path]; ok {
		return int64(len(text)), true
	}
	return 0, false
}

func (f *winFake) ReadText(path string) (string, error) {
	f.rec1("read_text", path)
	text, ok := f.files[path]
	if !ok {
		return "", os.ErrNotExist
	}
	return text, nil
}

// SHA256Stream 复刻 `file_sha256`：`open("rb")` + 分块读。
// **口径 ②**：循环终止那次空读不进契约（内容非空才记 `read`）。
func (f *winFake) SHA256Stream(path string) (string, error) {
	f.recN("open", path, "rb")
	text, ok := f.files[path]
	if !ok {
		return "", os.ErrNotExist
	}
	if text != "" {
		f.rec1("read", path)
	}
	digest := sha256.Sum256([]byte(text))
	return hex.EncodeToString(digest[:]), nil
}

// Glob 复刻 `sorted(base.glob(pattern))`（**一层**，已排序；口径 ④）。
func (f *winFake) Glob(base string, pattern string) []string {
	f.recN("glob", base, pattern)
	out := append([]string{}, f.glob[base+"\x00"+pattern]...)
	sort.Strings(out)
	return out
}

// Rglob 复刻 `Path(root).rglob(pattern)`（**不排序** —— 那一处参考实现没带 `sorted`）。
func (f *winFake) Rglob(root string, pattern string) []string {
	f.recN("rglob", root, pattern)
	return append([]string{}, f.rglob[root+"\x00"+pattern]...)
}

func (f *winFake) WriteText(path string, text string, newline string) error {
	converted := text
	switch newline {
	case "\r\n":
		converted = strings.ReplaceAll(text, "\n", "\r\n")
	case "\r":
		converted = strings.ReplaceAll(text, "\n", "\r")
	}
	f.recN("write_text", path, converted)
	f.files[path] = converted
	return nil
}

func (f *winFake) MkdirAll(path string) error {
	f.recN("mkdir", path, true, true)
	chain := []string{}
	current := path
	for current != "" && current != "/" && current != "." {
		chain = append(chain, current)
		index := strings.LastIndex(current, "/")
		if index <= 0 {
			current = "/"
			break
		}
		current = current[:index]
	}
	if strings.HasPrefix(path, "/") {
		chain = append(chain, "/")
	}
	for _, item := range chain {
		f.dirs[item] = true
	}
	return nil
}

func (f *winFake) CopyFile(source string, target string) error {
	f.recN("copy2", source, target)
	if msg := f.copies[source]; msg != "" {
		return &winTypedError{name: "_FakeOSError", msg: msg}
	}
	text, ok := f.files[source]
	if !ok {
		return os.ErrNotExist
	}
	f.files[target] = text
	return nil
}

func (f *winFake) RemoveAll(path string) error {
	f.rec1("rmtree", path)
	prefix := strings.TrimRight(path, "/") + "/"
	for key := range f.files {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.files, key)
		}
	}
	for key := range f.dirs {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.dirs, key)
		}
	}
	return nil
}

// ── ZIPReader ──────────────────────────────────────────────────────────────

// Names 复刻 `zf.namelist()`（**口径 ⑤**：`zip` 在"第一次真的用到"时记一次）。
func (f *winFake) Names(archive string) ([]string, error) {
	spec, ok := f.zips[archive]
	if !ok {
		return nil, os.ErrNotExist
	}
	f.rec1("zip", archive)
	return append([]string{}, spec.names...), nil
}

func (f *winFake) Read(archive string, name string) ([]byte, error) {
	f.rec1("zip_open", name)
	spec, ok := f.zips[archive]
	if !ok {
		return nil, os.ErrNotExist
	}
	text, ok := spec.read[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return []byte(text), nil
}

// ── 用例装载 ───────────────────────────────────────────────────────────────

func newWinFake(t *testing.T, c *pyjson.Object) *winFake {
	t.Helper()
	f := &winFake{
		files:     map[string]string{},
		dirs:      map[string]bool{},
		glob:      map[string][]string{},
		rglob:     map[string][]string{},
		zips:      map[string]winZipSpec{},
		runs:      map[string]*pyjson.Object{},
		which:     map[string]string{},
		env:       map[string]string{},
		artifacts: map[string][]string{},
		copies:    map[string]string{},
		osName:    "posix",
		home:      "<HOME>",
		embed:     "/app/meipass",
		registry:  pyjson.NewObject(),
		client:    pyjson.NewObject(),
		docker:    pyjson.NewObject(),
	}
	fs := golden.Obj(cval(c, "fs"))
	if files := golden.Obj(cval(fs, "files")); files != nil {
		for _, field := range files.Fields() {
			f.files[field.Key] = textOf(field.Value)
		}
	}
	for _, item := range carr(fs, "dirs") {
		f.dirs[textOf(item)] = true
	}
	for _, item := range carr(fs, "glob") {
		parts, _ := item.([]any)
		if len(parts) != 3 {
			continue
		}
		f.glob[textOf(parts[0])+"\x00"+textOf(parts[1])] = stringsOf(parts[2])
	}
	for _, item := range carr(fs, "rglob") {
		parts, _ := item.([]any)
		if len(parts) != 3 {
			continue
		}
		f.rglob[textOf(parts[0])+"\x00"+textOf(parts[1])] = stringsOf(parts[2])
	}
	if zips := golden.Obj(cval(c, "zips")); zips != nil {
		for _, field := range zips.Fields() {
			spec := golden.Obj(field.Value)
			entry := winZipSpec{names: clist(spec, "names"),
				read: map[string]string{}, extract: map[string]string{}}
			for _, item := range objectFields(golden.Obj(cval(spec, "read"))) {
				entry.read[item.Key] = textOf(item.Value)
			}
			for _, item := range objectFields(golden.Obj(cval(spec, "extract"))) {
				entry.extract[item.Key] = textOf(item.Value)
			}
			f.zips[field.Key] = entry
		}
	}
	for _, field := range objectFields(golden.Obj(cval(c, "runs"))) {
		f.runs[field.Key] = golden.Obj(field.Value)
	}
	for _, field := range objectFields(golden.Obj(cval(c, "which"))) {
		f.which[field.Key] = textOf(field.Value)
	}
	for _, field := range objectFields(golden.Obj(cval(c, "env"))) {
		f.env[field.Key] = textOf(field.Value)
	}
	if machine := golden.Obj(cval(c, "machine")); machine != nil {
		if value := cstr(machine, "osname"); value != "" {
			f.osName = value
		}
		if value := cstr(machine, "home"); value != "" {
			f.home = value
		}
		if value := cstr(machine, "embed"); value != "" {
			f.embed = value
		}
		for _, item := range carr(machine, "mkdtemp") {
			f.mkdtemps = append(f.mkdtemps, textOf(item))
		}
	}
	if value := golden.Obj(cval(c, "registry")); value != nil {
		f.registry = value
	}
	if value := golden.Obj(cval(c, "client")); value != nil {
		f.client = value
	}
	if value := golden.Obj(cval(c, "docker")); value != nil {
		f.docker = value
	}
	if artifacts := golden.Obj(cval(c, "artifacts")); artifacts != nil {
		for _, field := range artifacts.Fields() {
			f.artifacts[field.Key] = stringsOf(field.Value)
		}
	}
	if copies := golden.Obj(cval(c, "copies")); copies != nil {
		for _, field := range copies.Fields() {
			f.copies[field.Key] = textOf(field.Value)
		}
	}
	f.asks = clist(c, "ask")
	if value := cstr(c, "winreg"); value == "none" {
		f.winregNone = true
	}
	return f
}

func objectFields(obj *pyjson.Object) []pyjson.Field {
	if obj == nil {
		return nil
	}
	return obj.Fields()
}

func stringsOf(value any) []string {
	items, _ := value.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, textOf(item))
	}
	return out
}

func textOf(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	}
	return ""
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────
func runWininstallCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	f := newWinFake(t, c)
	deps := f.deps()
	var value any
	var err error
	switch fn := cstr(c, "fn"); fn {
	case "parse_args":
		value = win.ParseArgs(clist(c, "argv"))

	case "register_arp":
		res := win.RegisterARP(deps, f.arpOptions(c))
		value = pyjson.NewObjectFrom(pyjson.F("registered", res.Registered),
			pyjson.F("last_error", res.LastError))

	case "unregister_arp":
		// 参考实现只回 bool（`False` 的三个原因被调用点吞掉）；`error` 那一半
		// 由 `assembly_test.go` 的守卫单测钉，不进本域契约。
		ok, _ := win.UnregisterARP(deps)
		value = pyjson.NewObjectFrom(pyjson.F("ok", ok))

	case "looks_like_payload":
		value = win.LooksLikePayload(deps, cstr(c, "zip"))

	case "payload_zip":
		found, has := win.PayloadZip(deps)
		if has {
			value = found
		}

	case "bundled_engine_zip":
		found, has := win.BundledEngineZip(deps)
		if has {
			value = found
		}

	case "version_from_zip":
		var version string
		version, err = win.VersionFromZip(deps, cstr(c, "zip"))
		value = version

	case "file_sha256":
		var digest string
		digest, err = win.FileSHA256(deps, cstr(c, "path"))
		value = digest

	case "winget_manifests":
		var files *pyjson.Object
		files, err = win.WingetManifests(deps, f.wingetOptions(c))
		value = files

	case "validate_manifest":
		ok, output := win.ValidateManifest(deps, cstr(c, "dir"), "")
		value = pyjson.NewObjectFrom(pyjson.F("ok", ok), pyjson.F("output", output))

	case "install_from_manifest":
		ok, output := win.InstallFromManifest(deps, cstr(c, "dir"), "",
			clist(c, "extra"), 0)
		value = pyjson.NewObjectFrom(pyjson.F("ok", ok), pyjson.F("output", output))

	case "find_engine_bundle":
		found, has := win.FindEngineBundle(deps, cstr(c, "payload"))
		if has {
			value = found
		}

	case "default_root_from_env":
		value = win.DefaultRootFromEnv(deps)

	case "write_result":
		args := win.ParseArgs(clist(c, "argv"))
		win.WriteResult(deps, args, golden.Obj(cval(c, "payload")))
		value = nil

	case "check_prereqs":
		value = win.CheckPrereqs(deps, cstr(c, "root"))

	case "perform_install":
		value, err = win.PerformInstall(deps, cstr(c, "payload"), f.performOptions(c))

	case "interactive_wizard":
		args := win.ParseArgs(clist(c, "argv"))
		value, err = win.InteractiveWizard(deps, args, f.ask, f.say,
			golden.Obj(cval(c, "plan")))

	case "constants":
		// 常量表不碰机器 → `calls` 必须为空表（与 regen 侧 `_c_constants` 对齐）。
		value = win.Constants()

	default:
		t.Fatalf("未知 fn：%s", fn)
	}
	if err != nil {
		value = pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	return pyjson.NewObjectFrom(pyjson.F("result", value), pyjson.F("calls", f.callsAny()))
}

func (f *winFake) arpOptions(c *pyjson.Object) win.ARPOptions {
	opts := golden.Obj(cval(c, "opts"))
	root := cstr(opts, "root")
	if root == "" {
		root = "<HOME>/AppData/Local/DeployFix"
	}
	return win.ARPOptions{
		Root:         root,
		Version:      cstr(opts, "version"),
		SizeKB:       golden.Int(opts, "size_kb"),
		UninstallCmd: cstr(opts, "uninstall_cmd"),
	}
}

func (f *winFake) wingetOptions(c *pyjson.Object) win.WingetOptions {
	opts := golden.Obj(cval(c, "opts"))
	return win.WingetOptions{
		SetupExe:     cstr(opts, "setup"),
		Version:      cstr(opts, "version"),
		URL:          cstr(opts, "url"),
		OutDir:       cstr(opts, "out_dir"),
		SHA256:       cstr(opts, "sha256"),
		SilentSwitch: cstr(opts, "silent_switch"),
	}
}

func (f *winFake) performOptions(c *pyjson.Object) win.PerformInstallOptions {
	opts := golden.Obj(cval(c, "opts"))
	return win.PerformInstallOptions{
		Root:     cstr(opts, "root"),
		Shortcut: cbool(opts, "shortcut"),
		Docker:   cstr(opts, "docker"),
		DryRun:   cbool(opts, "dry_run"),
		Say:      f.say,
	}
}
