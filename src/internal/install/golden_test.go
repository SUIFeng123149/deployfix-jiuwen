package install_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
)

func TestGoldenInstall(t *testing.T) {
	const wantCases = 98

	cases, expected, err := golden.Load("install")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = expandInstallCase(cases)
	allowed, err := golden.LoadAllowed("install")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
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
		got := maskInstallResult(runInstallCase(t, c))
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenInstall(wantCanon, 1600), shortenInstall(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenInstall(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

func expandInstallCase(cases *pyjson.Object) *pyjson.Object {
	return mapInstallText(cases, func(text string) string {
		return strings.NewReplacer("<LIVE_HOME>", installGoldenHome,
			"<REAL_HOME>", installGoldenHome).Replace(text)
	})
}

// maskInstallResult 把展开后的固定 home 掩回 `<HOME>`。
func maskInstallResult(value any) any { return mapInstallAny(value, maskInstallText) }

func maskInstallText(text string) string {
	return strings.ReplaceAll(text, installGoldenHome, "<HOME>")
}

func mapInstallText(value any, rewrite func(string) string) *pyjson.Object {
	obj, ok := value.(*pyjson.Object)
	if !ok || obj == nil {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(rewrite(field.Key), mapInstallAny(field.Value, rewrite))
	}
	return out
}

func mapInstallAny(value any, rewrite func(string) string) any {
	switch typed := value.(type) {
	case string:
		return rewrite(typed)
	case *pyjson.Object:
		return mapInstallText(typed, rewrite)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, mapInstallAny(item, rewrite))
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, item := range typed {
			out[key] = mapInstallAny(item, rewrite)
		}
		return out
	}
	return value
}

// installGoldenHome 是 regen 侧那个固定 home（`cases.json` 的 `home` 字段）。
const installGoldenHome = "/home/tester"

// ── 假件（与 regen.py 的注入面一一对应）────────────────────────────────────

type insZipEntry struct {
	name  string
	isDir bool
	attr  uint32
	data  string
}

type insFake struct {
	files map[string]string
	bins  map[string][]byte
	dirs  map[string]bool
	glob  map[[2]string][]string
	modes map[string]uint32
	execs map[string]bool
	zips  map[string][]insZipEntry
	runs  map[string]map[string]any
	raise map[string]bool
	which map[string]string

	env     map[string]string
	machine insMachine
	mkdirs  []string

	desktopDir string

	calls []*pyjson.Object
}

type insMachine struct {
	platform    string
	osName      string
	executable  string
	frozen      bool
	tempDir     string
	home        string
	cwd         string
	platformKey string
	stamp       string
}

func (f *insFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *insFake) callsAny() []any {
	out := make([]any, 0, len(f.calls))
	for _, item := range f.calls {
		out = append(out, item)
	}
	return out
}

func (f *insFake) deps() install.Deps {
	return install.Deps{
		FS:         f,
		ZIP:        f,
		Run:        f.run,
		Which:      f.whichTool,
		Environ:    f.environ,
		HomeDir:    func() string { return f.machine.home },
		Platform:   func() string { return f.machine.platform },
		OSName:     func() string { return f.machine.osName },
		Executable: func() string { return f.machine.executable },
		Frozen:     func() bool { return f.machine.frozen },
		TempDir:    func() string { return f.machine.tempDir },
		Mkdtemp:    f.mkdtemp,
		GMTime:     func() time.Time { f.record(pyjson.F("gmtime", true)); return time.Unix(1758370000, 0).UTC() },
		Strftime: func(format string, _ time.Time) string {
			f.record(pyjson.F("strftime", format))
			return f.machine.stamp
		},
		PlatformKey: func() string { return f.machine.platformKey },
		UnregisterARP: func() error {
			f.record(pyjson.F("unregister_arp", true))
			return nil
		},
		ErrorType:  f.errorType,
		GateEnv:    func(string) string { return "1" },
		DesktopDir: func() string { return f.desktopDir },
		ShortcutWrite: func(request install.ShortcutRequest) (install.ShortcutResult, error) {
			f.record(pyjson.F("shortcut", []any{request.Where, request.Link,
				request.Exe, request.Target, request.PowerShell}))
			return install.ShortcutResult{Code: 0, Resolved: request.Exe}, nil
		},
	}
}

// ── FileSystem ─────────────────────────────────────────────────────────────

func (f *insFake) IsFile(path string) bool {
	f.record(pyjson.F("is_file", path))
	if _, ok := f.files[path]; ok {
		return true
	}
	_, ok := f.bins[path]
	return ok
}

func (f *insFake) IsDir(path string) bool {
	f.record(pyjson.F("is_dir", path))
	return f.dirs[path]
}

func (f *insFake) Exists(path string) bool {
	f.record(pyjson.F("exists", path))
	if f.IsFileQuiet(path) {
		return true
	}
	return f.dirs[path]
}

func (f *insFake) IsFileQuiet(path string) bool {
	if _, ok := f.files[path]; ok {
		return true
	}
	_, ok := f.bins[path]
	return ok
}

func (f *insFake) StatSize(path string) (int64, bool) {
	f.record(pyjson.F("stat", path))
	if text, ok := f.files[path]; ok {
		return int64(len(text)), true
	}
	if data, ok := f.bins[path]; ok {
		return int64(len(data)), true
	}
	return 0, false
}

func (f *insFake) ReadBytes(path string) ([]byte, error) {
	f.record(pyjson.F("read_bytes", path))
	if text, ok := f.files[path]; ok {
		return []byte(text), nil
	}
	if data, ok := f.bins[path]; ok {
		return data, nil
	}
	return nil, os.ErrNotExist
}

func (f *insFake) ReadText(path string) (string, error) {
	f.record(pyjson.F("read_text", path))
	if text, ok := f.files[path]; ok {
		return text, nil
	}
	if data, ok := f.bins[path]; ok {
		return string(data), nil
	}
	return "", os.ErrNotExist
}

func (f *insFake) SHA256Stream(path string) (string, error) {
	f.record(pyjson.F("open", []any{path, "rb"}))
	data, err := f.rawBytes(path)
	if err != nil {
		return "", err
	}
	if len(data) > 0 {
		f.record(pyjson.F("read", path))
	}
	return sha256HexForTest(data), nil
}

func (f *insFake) rawBytes(path string) ([]byte, error) {
	if text, ok := f.files[path]; ok {
		return []byte(text), nil
	}
	if data, ok := f.bins[path]; ok {
		return data, nil
	}
	return nil, os.ErrNotExist
}

func (f *insFake) WriteText(path string, text string) error {
	f.record(pyjson.F("write_text", []any{path, text}))
	f.files[path] = text
	delete(f.bins, path)
	return nil
}

func (f *insFake) WriteStream(path string, data []byte) error {
	f.record(pyjson.F("open", []any{path, "wb"}))
	f.record(pyjson.F("copyfileobj", path))
	copied := make([]byte, len(data))
	copy(copied, data)
	f.bins[path] = copied
	delete(f.files, path)
	return nil
}

func (f *insFake) MkdirAll(path string) error {
	f.record(pyjson.F("mkdir", []any{path, true, true}))
	for _, item := range pathChain(path) {
		f.dirs[item] = true
	}
	return nil
}

func (f *insFake) Chmod(path string, mode uint32) error {
	f.record(pyjson.F("chmod", []any{path, int(mode)}))
	f.modes[path] = mode
	return nil
}

func (f *insFake) CopyFile(source string, target string) error {
	f.record(pyjson.F("copy2", []any{source, target}))
	if text, ok := f.files[source]; ok {
		f.files[target] = text
		delete(f.bins, target)
		return nil
	}
	if data, ok := f.bins[source]; ok {
		copied := make([]byte, len(data))
		copy(copied, data)
		f.bins[target] = copied
		delete(f.files, target)
		return nil
	}
	return os.ErrNotExist
}

func (f *insFake) Remove(path string) error {
	f.record(pyjson.F("unlink", path))
	delete(f.files, path)
	delete(f.bins, path)
	return nil
}

func (f *insFake) RemoveAll(path string) error {
	f.record(pyjson.F("rmtree", path))
	prefix := strings.TrimRight(path, "/") + "/"
	for key := range f.files {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.files, key)
		}
	}
	for key := range f.bins {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.bins, key)
		}
	}
	for key := range f.dirs {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.dirs, key)
		}
	}
	for key := range f.modes {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.modes, key)
		}
	}
	for key := range f.execs {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.execs, key)
		}
	}
	return nil
}

func (f *insFake) IterDir(path string) ([]string, error) {
	f.record(pyjson.F("iterdir", path))
	prefix := strings.TrimRight(path, "/") + "/"
	seen := map[string]bool{}
	for key := range f.files {
		if strings.HasPrefix(key, prefix) {
			seen[prefix+strings.SplitN(key[len(prefix):], "/", 2)[0]] = true
		}
	}
	for key := range f.bins {
		if strings.HasPrefix(key, prefix) {
			seen[prefix+strings.SplitN(key[len(prefix):], "/", 2)[0]] = true
		}
	}
	for key := range f.dirs {
		if strings.HasPrefix(key, prefix) {
			if rest := key[len(prefix):]; rest != "" {
				seen[prefix+strings.SplitN(rest, "/", 2)[0]] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for key := range seen {
		out = append(out, key)
	}
	sort.Strings(out)
	return out, nil
}

func (f *insFake) Resolve(path string) string {
	f.record(pyjson.F("resolve", path))
	return resolvePosix(f.machine.cwd, path)
}

func (f *insFake) Rglob(root string, pattern string) []string {
	f.record(pyjson.F("rglob", []any{root, pattern}))
	return append([]string{}, f.glob[[2]string{root, pattern}]...)
}

func (f *insFake) Access(path string) bool {
	f.record(pyjson.F("access", path))
	return f.execs[path]
}

// ── ZIPArchive ─────────────────────────────────────────────────────────────

func (f *insFake) Infolist(archive string) ([]install.ZIPEntry, error) {
	f.record(pyjson.F("zip", archive))
	rows, present := f.zips[archive]
	if !present {
		return nil, os.ErrNotExist
	}
	out := make([]install.ZIPEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, install.ZIPEntry{Filename: row.name, IsDir: row.isDir, ExternalAttr: row.attr})
	}
	return out, nil
}

func (f *insFake) Read(archive string, filename string) ([]byte, error) {
	f.record(pyjson.F("zip_open", filename))
	for _, row := range f.zips[archive] {
		if row.name == filename {
			return []byte(row.data), nil
		}
	}
	return nil, os.ErrNotExist
}

// ── Run / Which / Mkdtemp / ErrorType ──────────────────────────────────────

type insRunError struct{ msg string }

func (e *insRunError) Error() string { return e.msg }

func (f *insFake) run(argv []string, options install.RunOptions) (*install.RunResult, error) {
	key := strings.Join(argv, " ")
	var env any
	if options.Env != nil {
		mapping := map[string]any{}
		for _, item := range options.Env {
			if index := strings.Index(item, "="); index >= 0 {
				mapping[item[:index]] = item[index+1:]
			}
		}
		env = mapping
	}
	var timeout any
	if options.TimeoutSeconds != 0 {
		timeout = options.TimeoutSeconds
	}
	f.record(pyjson.F("run", stringsToAnyForTest(argv)), pyjson.F("timeout", timeout), pyjson.F("env", env))
	if f.raise[key] {
		return nil, &insRunError{msg: "[Errno 2] No such file or directory"}
	}
	row := f.runs[key]
	code := 0
	if value, ok := row["rc"]; ok {
		code = intOf(value)
	}
	return &install.RunResult{Code: code, Stdout: strOf(row["stdout"]), Stderr: strOf(row["stderr"])}, nil
}

func (f *insFake) errorType(err error) string {
	var typed *insRunError
	if errors.As(err, &typed) {
		return "FileNotFoundError"
	}
	return "OSError"
}

func (f *insFake) whichTool(name string) string {
	f.record(pyjson.F("which", name))
	return f.which[name]
}

func (f *insFake) environ(name string) string { return f.env[name] }

func (f *insFake) mkdtemp(prefix string) (string, error) {
	f.record(pyjson.F("mkdtemp", prefix))
	if len(f.mkdirs) == 0 {
		return "", errors.New("用例没有声明 mkdtemp 的返回路径")
	}
	next := f.mkdirs[0]
	f.mkdirs = f.mkdirs[1:]
	return next, nil
}

// ── 用例装载 ───────────────────────────────────────────────────────────────

func newInsFake(c *pyjson.Object) *insFake {
	f := &insFake{
		files: map[string]string{},
		bins:  map[string][]byte{},
		dirs:  map[string]bool{},
		glob:  map[[2]string][]string{},
		modes: map[string]uint32{},
		execs: map[string]bool{},
		zips:  map[string][]insZipEntry{},
		runs:  map[string]map[string]any{},
		raise: map[string]bool{},
		which: map[string]string{},
		env:   map[string]string{},
		machine: insMachine{
			platform: "linux", osName: "posix", executable: "/usr/bin/python3",
			tempDir: "/tmp", home: installGoldenHome, cwd: "/proj",
			platformKey: "linux-x86_64", stamp: "2026-09-20T12:00:00Z",
		},
	}
	f.desktopDir = golden.Str(c, "desktop_dir")
	if f.desktopDir == "" {
		f.desktopDir = f.machine.home + "/Desktop"
	}
	if fs := golden.Obj(golden.Value(c, "fs")); fs != nil {
		if files := golden.Obj(golden.Value(fs, "files")); files != nil {
			for _, field := range files.Fields() {
				f.files[field.Key] = strOf(field.Value)
			}
		}
		if bins := golden.Obj(golden.Value(fs, "bin")); bins != nil {
			for _, field := range bins.Fields() {
				f.bins[field.Key] = []byte(strOf(field.Value))
			}
		}
		for _, item := range golden.Arr(fs, "dirs") {
			if text, ok := item.(string); ok {
				for _, part := range pathChain(text) {
					f.dirs[part] = true
				}
			}
		}
		for _, raw := range golden.Arr(fs, "glob") {
			row := asArr(raw)
			if len(row) < 3 {
				continue
			}
			root, pattern := strOf(row[0]), strOf(row[1])
			items := []string{}
			for _, entry := range asArr(row[2]) {
				items = append(items, strOf(entry))
			}
			f.glob[[2]string{root, pattern}] = items
		}
		for _, item := range golden.Arr(fs, "exec") {
			f.execs[strOf(item)] = true
		}
	}
	if zips := golden.Obj(golden.Value(c, "zips")); zips != nil {
		for _, field := range zips.Fields() {
			rows := []insZipEntry{}
			for _, raw := range asArr(field.Value) {
				row := asArr(raw)
				if len(row) < 4 {
					continue
				}
				isDir := false
				if flag, ok := row[1].(bool); ok {
					isDir = flag
				}
				rows = append(rows, insZipEntry{name: strOf(row[0]), isDir: isDir,
					attr: uint32(intOf(row[2])), data: strOf(row[3])})
			}
			f.zips[field.Key] = rows
		}
	}
	if runs := golden.Obj(golden.Value(c, "runs")); runs != nil {
		for _, field := range runs.Fields() {
			row := golden.Obj(field.Value)
			mapping := map[string]any{}
			if row != nil {
				for _, item := range row.Fields() {
					mapping[item.Key] = item.Value
				}
			}
			f.runs[field.Key] = mapping
		}
	}
	for _, item := range golden.Arr(c, "run_raise") {
		f.raise[strOf(item)] = true
	}
	if which := golden.Obj(golden.Value(c, "which")); which != nil {
		for _, field := range which.Fields() {
			f.which[field.Key] = strOf(field.Value)
		}
	}
	for _, item := range golden.Arr(c, "mkdtemp") {
		f.mkdirs = append(f.mkdirs, strOf(item))
	}
	if env := golden.Obj(golden.Value(c, "env")); env != nil {
		for _, field := range env.Fields() {
			f.env[field.Key] = strOf(field.Value)
		}
	}
	if machine := golden.Obj(golden.Value(c, "machine")); machine != nil {
		if golden.Has(machine, "platform") {
			f.machine.platform = golden.Str(machine, "platform")
		}
		if golden.Has(machine, "osname") {
			f.machine.osName = golden.Str(machine, "osname")
		}
		if golden.Has(machine, "executable") {
			f.machine.executable = golden.Str(machine, "executable")
		}
		f.machine.frozen = golden.Bool(machine, "frozen")
		if golden.Has(machine, "tempdir") {
			f.machine.tempDir = golden.Str(machine, "tempdir")
		}
		if golden.Has(machine, "home") {
			f.machine.home = golden.Str(machine, "home")
		}
		if golden.Has(machine, "cwd") {
			f.machine.cwd = golden.Str(machine, "cwd")
		}
	}
	return f
}

func captureInstall(fn func() (any, error)) any {
	value, err := fn()
	if err == nil {
		return pyjson.NewObjectFrom(pyjson.F("ok", true), pyjson.F("value", nilifyInstall(value)))
	}
	var installErr *install.InstallError
	if errors.As(err, &installErr) {
		return pyjson.NewObjectFrom(pyjson.F("ok", false),
			pyjson.F("error", "InstallError"), pyjson.F("message", err.Error()))
	}
	var clientErr *install.ClientInstallError
	if errors.As(err, &clientErr) {
		return pyjson.NewObjectFrom(pyjson.F("ok", false),
			pyjson.F("error", "ClientInstallError"), pyjson.F("message", err.Error()))
	}
	return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
}

func plainInstall(fn func() (any, error)) any {
	value, err := fn()
	if err != nil {
		return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	return value
}

func runInstallCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	f := newInsFake(c)
	deps := f.deps()
	fn := golden.Str(c, "fn")
	sayCapture := func() (*[]any, func(string)) {
		said := []any{}
		return &said, func(message string) { said = append(said, message) }
	}
	result := func(value any) *pyjson.Object {
		return pyjson.NewObjectFrom(pyjson.F("result", nilifyInstall(value)), pyjson.F("calls", f.callsAny()))
	}
	switch fn {
	// ── engine installer：路径与护栏 ────────────────────────────────────────
	case "eng_default_root":
		return result(install.EngineDefaultRoot(deps, golden.Str(c, "platform_value")))
	case "eng_data_root":
		return result(install.EngineDataRoot(deps))
	case "eng_check_root_allowed":
		return result(captureInstall(func() (any, error) {
			return nil, install.EngineCheckRootAllowed(deps, golden.Str(c, "root"))
		}))
	// ── engine installer：运行时发现 ────────────────────────────────────────
	case "eng_find_runtime":
		return result(captureInstall(func() (any, error) {
			return install.FindRuntime(deps, golden.Str(c, "explicit"))
		}))
	case "eng_runtime_ok":
		timeout := int(golden.Int(c, "timeout"))
		if timeout == 0 {
			timeout = 20
		}
		return result(install.RuntimeOK(deps, golden.Str(c, "exe"), timeout))
	case "eng_provision_uv":
		return result(captureInstall(func() (any, error) {
			said, say := sayCapture()
			runtime, err := install.ProvisionRuntimeWithUV(deps, golden.Str(c, "root"), say)
			if err != nil {
				return nil, err
			}
			return pyjson.NewObjectFrom(pyjson.F("runtime", runtime), pyjson.F("said", *said)), nil
		}))
	// ── engine installer：规划与安装 ────────────────────────────────────────
	case "eng_plan_install":
		return result(captureInstall(func() (any, error) {
			plan, err := install.EnginePlanInstall(deps, golden.Str(c, "bundle"), install.EnginePlanOptions{
				Root:     golden.Str(c, "root"),
				Runtime:  golden.Str(c, "runtime"),
				DryRun:   golden.Bool(c, "dry_run"),
				Platform: golden.Str(c, "platform_value"),
			})
			if err != nil {
				return nil, err
			}
			return plan.ToDict(), nil
		}))
	case "eng_extract_bundle":
		return result(captureInstall(func() (any, error) {
			created := []string{}
			meta, err := install.ExtractBundle(deps, golden.Str(c, "bundle"),
				golden.Str(c, "engine_target"), &created, func(string) {})
			if err != nil {
				return nil, err
			}
			return pyjson.NewObjectFrom(pyjson.F("meta", meta),
				pyjson.F("created", stringsToAnyForTest(created))), nil
		}))
	case "eng_launcher":
		return result(plainInstall(func() (any, error) {
			return install.EngineWriteLauncher(deps, golden.Str(c, "root"), golden.Str(c, "runtime"))
		}))
	case "eng_install":
		return result(captureInstall(func() (any, error) {
			said, say := sayCapture()
			manifest, err := install.EngineInstall(deps, golden.Str(c, "bundle"), install.EngineInstallOptions{
				Root:     golden.Str(c, "root"),
				Runtime:  golden.Str(c, "runtime"),
				Force:    golden.Bool(c, "force"),
				FromUV:   golden.Bool(c, "from_uv"),
				Platform: golden.Str(c, "platform_value"),
				Verify:   !golden.Has(c, "verify") || golden.Bool(c, "verify"),
				Say:      say,
			})
			if err != nil {
				return nil, err
			}
			return pyjson.NewObjectFrom(pyjson.F("manifest", manifest), pyjson.F("said", *said)), nil
		}))
	case "eng_hash_files":
		return result(plainInstall(func() (any, error) {
			return install.EngineHashFiles(deps, golden.Str(c, "root"))
		}))
	case "eng_iter_files":
		return result(stringsToAnyForTest(install.EngineIterFiles(deps, golden.Str(c, "root"))))
	// ── engine installer：校验 / 状态 / 卸载 ────────────────────────────────
	case "eng_read_manifest":
		return result(install.EngineReadManifest(deps, golden.Str(c, "root")))
	case "eng_verify_install":
		return result(func() any {
			timeout := int(golden.Int(c, "timeout"))
			if timeout == 0 {
				timeout = 120
			}
			ok, output := install.EngineVerifyInstall(deps, golden.Str(c, "root"), timeout)
			return pyjson.NewObjectFrom(pyjson.F("ok", ok), pyjson.F("output", output))
		}())
	case "eng_status":
		return result(install.EngineStatus(deps, golden.Str(c, "root")))
	case "eng_uninstall":
		return result(captureInstall(func() (any, error) {
			said, say := sayCapture()
			out, err := install.EngineUninstall(deps, install.EngineUninstallOptions{
				Root:  golden.Str(c, "root"),
				Purge: golden.Bool(c, "purge"),
				Force: golden.Bool(c, "force"),
				Say:   say,
			})
			if err != nil {
				return nil, err
			}
			return pyjson.NewObjectFrom(pyjson.F("result", out), pyjson.F("said", *said)), nil
		}))
	// ── client installer：路径与护栏 ────────────────────────────────────────
	case "cli_default_root":
		return result(install.ClientDefaultRoot(deps, golden.Str(c, "platform_value")))
	case "cli_data_root":
		return result(install.ClientDataRoot(deps))
	case "cli_platform_key":
		return result(install.PlatformKeyFor(golden.Str(c, "system"), golden.Str(c, "machine_name")))
	case "cli_check_root_allowed":
		return result(captureInstall(func() (any, error) {
			return nil, install.ClientCheckRootAllowed(deps, golden.Str(c, "root"))
		}))
	case "cli_looks_like_our_install":
		return result(install.ClientLooksLikeOurInstall(deps, golden.Str(c, "target")))
	// ── client installer：源定位与解包 ──────────────────────────────────────
	case "cli_find_payload":
		return result(captureInstall(func() (any, error) {
			exe, staging, err := install.FindPayload(deps, golden.Str(c, "source"),
				orDefault(golden.Str(c, "name"), "DeployFix"))
			if err != nil {
				return nil, err
			}
			if staging != "" {
				_ = f.RemoveAll(staging)
			}
			return pyjson.NewObjectFrom(pyjson.F("exe", exe), pyjson.F("staged", staging != "")), nil
		}))
	case "cli_extract_zip":
		return result(captureInstall(func() (any, error) {
			return nil, install.ExtractZip(deps, golden.Str(c, "archive"), golden.Str(c, "target"))
		}))
	case "cli_plan_install":
		return result(captureInstall(func() (any, error) {
			return install.ClientPlanInstall(deps, golden.Str(c, "source"), golden.Str(c, "root"),
				golden.Str(c, "platform_value"))
		}))
	// ── client installer：安装与让位替换 ────────────────────────────────────
	case "cli_copy_payload":
		return result(captureInstall(func() (any, error) {
			said, say := sayCapture()
			if err := install.ClientCopyPayload(deps, golden.Str(c, "source_dir"),
				golden.Str(c, "app_target"), say); err != nil {
				return nil, err
			}
			return pyjson.NewObjectFrom(pyjson.F("said", *said)), nil
		}))
	case "cli_install":
		return result(captureInstall(func() (any, error) {
			said, say := sayCapture()
			timeout := int(golden.Int(c, "timeout"))
			if timeout == 0 {
				timeout = 300
			}
			out, err := install.ClientInstall(deps, golden.Str(c, "source"), install.ClientInstallOptions{
				Root:     golden.Str(c, "root"),
				Force:    golden.Bool(c, "force"),
				Shortcut: golden.Bool(c, "shortcut"),
				Verify:   !golden.Has(c, "verify") || golden.Bool(c, "verify"),
				Timeout:  timeout,
				Platform: golden.Str(c, "platform_value"),
				KeepRoot: golden.Bool(c, "keep_root"),
				Say:      say,
			})
			if err != nil {
				return nil, err
			}
			return pyjson.NewObjectFrom(pyjson.F("result", out.ToDict()),
				pyjson.F("said", *said), pyjson.F("steps", stringsToAnyForTest(out.Steps))), nil
		}))
	case "cli_install_files":
		return result(stringsToAnyForTest(install.ClientInstallFiles(deps, golden.Str(c, "root"))))
	case "cli_hash_files":
		return result(plainInstall(func() (any, error) {
			return install.ClientHashFiles(deps, golden.Str(c, "root"))
		}))
	case "cli_bundle_version":
		return result(install.ClientBundleVersion(deps, golden.Str(c, "root")))
	// ── client installer：校验 / 清单 / 卸载 ────────────────────────────────
	case "cli_verify_install":
		return result(func() any {
			timeout := int(golden.Int(c, "timeout"))
			if timeout == 0 {
				timeout = 300
			}
			ok, output := install.ClientVerifyInstall(deps, golden.Str(c, "root"), timeout, nil)
			return pyjson.NewObjectFrom(pyjson.F("ok", ok), pyjson.F("output", output))
		}())
	case "cli_run_clean":
		return result(func() any {
			timeout := int(golden.Int(c, "timeout"))
			if timeout == 0 {
				timeout = 60
			}
			code, output := install.ClientRunClean(deps, golden.Str(c, "exe"), golden.StrList(c, "args"), timeout)
			return pyjson.NewObjectFrom(pyjson.F("code", code), pyjson.F("output", output))
		}())
	case "cli_installed_version":
		return result(install.ClientInstalledVersion(deps, golden.Str(c, "exe")))
	case "cli_looks_like_templates":
		return result(install.ClientLooksLikeTemplates(golden.Str(c, "output"), int(golden.Int(c, "code"))))
	case "cli_read_manifest":
		return result(install.ClientReadManifest(deps, golden.Str(c, "root")))
	case "cli_status":
		return result(install.ClientStatus(deps, golden.Str(c, "root")))
	case "cli_uninstall":
		return result(captureInstall(func() (any, error) {
			said, say := sayCapture()
			out, err := install.ClientUninstall(deps, install.ClientUninstallOptions{
				Root:  golden.Str(c, "root"),
				Purge: golden.Bool(c, "purge"),
				Say:   say,
			})
			if err != nil {
				return nil, err
			}
			return pyjson.NewObjectFrom(pyjson.F("result", out), pyjson.F("said", *said)), nil
		}))
	case "constants":
		return pyjson.NewObjectFrom(pyjson.F("result", constantsInstall()), pyjson.F("calls", []any{}))
	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

func constantsInstall() *pyjson.Object { return install.Constants() }

// ── 极小助手 ───────────────────────────────────────────────────────────────

func resolvePosix(cwd string, path string) string {
	text := normPosix(path)
	if !strings.HasPrefix(text, "/") {
		base := strings.TrimRight(cwd, "/")
		if text == "." {
			text = base
		} else {
			text = base + "/" + text
		}
	}
	stack := []string{}
	for _, part := range strings.Split(text, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		default:
			stack = append(stack, part)
		}
	}
	return "/" + strings.Join(stack, "/")
}

func normPosix(path string) string {
	if path == "" {
		return "."
	}
	rooted := strings.HasPrefix(path, "/")
	parts := []string{}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." {
			continue
		}
		parts = append(parts, part)
	}
	if rooted {
		return "/" + strings.Join(parts, "/")
	}
	if len(parts) == 0 {
		return "."
	}
	return strings.Join(parts, "/")
}

func pathChain(path string) []string {
	out := []string{}
	current := normPosix(path)
	for {
		out = append(out, current)
		if current == "/" || current == "." {
			break
		}
		next := resolvePosix("/", parentPosix(current))
		if next == current {
			break
		}
		current = next
	}
	return out
}

func parentPosix(path string) string {
	text := normPosix(path)
	if text == "/" || text == "." {
		return text
	}
	index := strings.LastIndex(text, "/")
	if index < 0 {
		return "."
	}
	if index == 0 {
		return "/"
	}
	return text[:index]
}

func strOf(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	}
	return ""
}

func intOf(value any) int {
	switch typed := value.(type) {
	case json.Number:
		number, err := typed.Int64()
		if err != nil {
			return 0
		}
		return int(number)
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	}
	return 0
}

func asArr(value any) []any {
	if items, ok := value.([]any); ok {
		return items
	}
	return nil
}

func orDefault(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func stringsToAnyForTest(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// sha256HexForTest 算字节的 sha256（与生产那份同一个实现；假件只是记账不同）。
func sha256HexForTest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func nilifyInstall(value any) any {
	if obj, ok := value.(*pyjson.Object); ok && obj == nil {
		return nil
	}
	return value
}
