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

// `install` 金标重放（P4 第三块）。
//
// 冻的是**安装器那五类判据**（判据 → 冻住的到底是什么）：
//
//  1. **路径与护栏**（`default_root` / `data_root` / `_check_root_allowed` × 两份实现）：
//     装到哪（平台分支 / 环境变量覆盖）、数据目录、拒装系统目录与"根过浅"；
//     **两份名单的差异是契约**（客户端那份多了 Windows 四项、且比对**做小写归一**）。
//  2. **源定位与解包**（`find_payload` / `_locate_exe` / `extract_zip`）：三种源形态、
//     **非法路径拒收**、`external_attr` 权限位还原（`extractall` 不还原 Unix 权限）。
//  3. **安装与回滚**（两份 `install`）：`install.json` 的**键序与字节**、启动器/README/
//     卸载脚本文本、`say` 进度文案、**装后自检失败必须回滚**。
//  4. **让位替换**（`keep_root` + `_install_files`）：默认"整根清掉"会连 `app.old-*`
//     一起删（更新器的备份活不过 install）；清单**跳过** `app.old-*` / `.update/`。
//  5. **校验 / 清单 / 卸载**：逐文件 sha256 与**记账次序**、BOM 容错（客户端容忍 / 引擎不容忍）、
//     `--purge` 删什么留什么、被改过的文件默认拒删、"正被本进程占用时先让位"。
//
// **注入面与 regen.py 一一对应**（字段名与顺序以 regen 侧为准；Go 侧多记一个字段 = 每条用例都红）：
// 假文件系统（读写两面 + `open`/`read`/`copy2`/`rmtree`/`copyfileobj`/`mkdir`/`chmod`/`rglob`/
// `resolve`/`iterdir`/`unlink`）/ 假 zip / 假子进程（argv + timeout + env）/ 假 which /
// 假 mkdtemp / 假时钟 / 假 environ / 假 machine（platform/osname/executable/frozen/tempdir/home/cwd）。
// `GateEnv` 一律"全开"—— 金标重放走的是**注入的假件**，生产闸门由 `assembly_test.go`
// 的哨兵单测单独钉（别在金标里验闸门）。
//
// **一条与 regen 侧不同的登记（有意差异，写在明处）**：regen 的假 `Path.read_text(encoding=…)`
// 会在 `encoding == "utf-8-sig"` 时剥 BOM（因为 Python 侧那件事就是 `encoding` 参数做的）；
// Go 侧没有 `encoding` 这个参数，**剥 BOM 是生产代码自己的事**（`ClientReadManifest` 调
// `stripBOM`、`EngineReadManifest` 不调）。所以 Go 的假 `ReadText` **原样返回**（不剥）——
// 两侧净行为相同，而"哪一半剥"这件事正好被 `eng_read_manifest_bom_rejected` /
// `cli_read_manifest_bom_tolerated` 这对用例冻住。
func TestGoldenInstall(t *testing.T) {
	// 与 cases.json 对账：改完 cases.json 记得同步改这里（少一条就是"用例被静默丢掉"）。
	// 92 → **98**（第十二批 V 轨：`eng_provision_uv` 5 条 + `eng_install_from_uv` 1 条）。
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

// ── `<LIVE_HOME>` / `<REAL_HOME>` 的 Go 侧对位 ──────────────────────────────
//
// regen 侧两步（**照抄这个次序**）：
//
//	① `live_expand(case, home)` —— 把 `<LIVE_HOME>` / `<REAL_HOME>` 展开成固定的
//	   `/home/tester` 与**跑 regen 那台机器**的真 home；
//	② `_mask_obj(结果, home)` —— 把展开后的真值掩码回 `<HOME>`。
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

	// desktopDir 是假件的"用户桌面"（第十二批 V 轨新增的注入点）。
	//
	// **为什么要有它**：`ClientMakeShortcut` 在 Windows 上会问 `Deps.DesktopDir()`，
	// 假件不给值就是 nil 解引用（而"金标里跑不到"这种理由撑不住：平台字段是用例给的，
	// 谁都能加一条 Windows 用例）。默认取用例机器的 home 下 `Desktop`。
	desktopDir string

	calls []*pyjson.Object
}

// insMachine 是"这台机器告诉我什么"（**取值原语 → 输入，不进 calls**）。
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

// deps 组装一份"全部走假件"的注入面（金标重放永远走这一份）。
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
		ErrorType: f.errorType,
		GateEnv:   func(string) string { return "1" },
		// 第十二批 V 轨的两条新缝（见 `insFake.desktopDir` 的注释）。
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

// ReadText **原样返回**（不剥 BOM）—— 见文件头那条"有意差异"。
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

// SHA256Stream 复刻 `_sha256`：`open("rb")` + **一次** `read`（空文件不记 `read` —— 见 regen 口径 ②）。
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

// WriteStream 复刻 zip 解包那一步：`open("wb")` + `shutil.copyfileobj`（**两次记账**）。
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

// IterDir 复刻 `sorted(target.iterdir())`（**已排序** —— regen 侧就是这样）。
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

// Rglob 返回**用例声明的顺序**（真 `pathlib.Path.rglob` 是 OS 顺序，见 regen 口径 ④）。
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
	// 假件的"用户桌面"：**由用例的 `desktop_dir` 字段给**（不给就按机器 home 下的 Desktop）。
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

// ── 抓文案（复刻 regen 的 `_captured`）──────────────────────────────────────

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

// plainInstall 复刻 regen 的 `run_case` 那一层 try/except：非 `_captured` 的错误只冻类名。
func plainInstall(fn func() (any, error)) any {
	value, err := fn()
	if err != nil {
		return pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	return value
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）─────────────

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
			timeout = 20 // 参考实现 _runtime_ok(exe, timeout=20)
		}
		return result(install.RuntimeOK(deps, golden.Str(c, "exe"), timeout))
	case "eng_provision_uv":
		// `provision_runtime_with_uv`（第十二批 V 轨：从"未迁移"变成落地）。
		// 参考实现收一个 `root` 参数（**它自己没用**，运行时落在 uv 的托管目录里）——
		// Go 侧同样收下、同样不用，只把它当"这条缝在那儿"的记号。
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
				timeout = 120 // 参考实现 verify_install(root, timeout=120)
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
		// 常量表不碰机器 → `calls` 必须为空表（与 regen 侧 `_c_constants` 对齐）。
		return pyjson.NewObjectFrom(pyjson.F("result", constantsInstall()), pyjson.F("calls", []any{}))
	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

// constantsInstall 走**生产的那一份**常量表（测试不许自己造一张表 ——
// 那样测的是"测试自己的表"，生产改错了也照样绿）。
func constantsInstall() *pyjson.Object { return install.Constants() }

// ── 极小助手 ───────────────────────────────────────────────────────────────

// resolvePosix 复刻 regen 的 `_resolve`（词法；相对路径接到用例给的 cwd 上）。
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

// normPosix 复刻 regen 的 `_norm`（构造期归一：去掉重复分隔符与 `.`，**保留 `..`**）。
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

// pathChain 复刻 `mkdir(parents=True)` 会创建的整条目录链。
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

// nilifyInstall 把**类型化的 nil**（`(*pyjson.Object)(nil)`）折成 untyped nil。
//
// 为什么必须折（§10.4 第 145 条同族）：`pyjson.CanonicalString` 见到 `*Object` 就取
// `x.fields` —— 一个"接口里装着 nil 指针"的值会让它**段错误**，于是"这一条根本没有期望值"
// 会被伪装成崩溃（读日志的人会去查被测代码，而真正的问题是测试自己的形状）。
func nilifyInstall(value any) any {
	if obj, ok := value.(*pyjson.Object); ok && obj == nil {
		return nil
	}
	return value
}
