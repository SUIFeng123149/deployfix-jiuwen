package release_test

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
)

// releaseGoldenHome 是 regen 侧那个固定 home（`cases.json` 的 `home` 字段）。
//
// 金标里凡是"跑 regen 那台机器的真 home"都被掩码成 `<HOME>`，所以 Go 侧只需要
// **一个能被掩回 `<HOME>` 的确定值**；`/home/tester` 就是金标生成时用的那一个。
const releaseGoldenHome = "/home/tester"

// expandReleaseCase 复刻 `live_expand(case, home)`：两个占位符 → 固定 home。
func expandReleaseCase(cases *pyjson.Object) *pyjson.Object {
	return mapReleaseText(cases, func(text string) string {
		return strings.NewReplacer("<LIVE_HOME>", releaseGoldenHome,
			"<REAL_HOME>", releaseGoldenHome).Replace(text)
	})
}

// maskReleaseResult 复刻 `_mask_obj(value, home)`：把展开后的固定 home 掩回 `<HOME>`。
func maskReleaseResult(value any) any {
	return mapReleaseText(value, func(text string) string {
		return strings.ReplaceAll(text, releaseGoldenHome, "<HOME>")
	})
}

// mapReleaseText 是"按字符串逐层重写保序对象"的那一层（键与值都要走 ——
// 假文件系统的键就是路径本身）。
func mapReleaseText(value any, rewrite func(string) string) *pyjson.Object {
	obj, ok := value.(*pyjson.Object)
	if !ok || obj == nil {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(rewrite(field.Key), mapReleaseAny(field.Value, rewrite))
	}
	return out
}

func mapReleaseAny(value any, rewrite func(string) string) any {
	switch typed := value.(type) {
	case string:
		return rewrite(typed)
	case *pyjson.Object:
		return mapReleaseText(typed, rewrite)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, mapReleaseAny(item, rewrite))
		}
		return out
	}
	return value
}

// `release/*`（`release.py` 1186 行 + `release_repo.py` 440 行）金标重放（P4 第一块）。
//
// 冻的是**发布与更新通道的六类判据**：
//
//  1. **版本比较按数字**（`"0.9.0" > "0.10.0"` 那种字符串比较的错法）；
//  2. **清单 schema 与键序**（更新器按它下载：顶层键序、`formats` 的形态序、
//     `name`/`notes` 为空时不进载荷、默认包只由 zip 设定）；
//  3. **老键兼容**（`darwin-*` / `*-aarch64` 读取侧仍认；同 OS 不同架构退让）；
//  4. **sha256 必校**（期望值为空 = 拒绝；不匹配只报前 16 位）+ 下载校验不过要删临时文件；
//  5. **更新检查的节流与落盘**（24h 内不重复外呼、失败当"没更新"、状态文件的 `indent=2`）；
//  6. **apt 的 `Packages` / `Release` 索引形状**（哈希段紧跟字段、空行会让 apt 完全不校验、
//     `size` 右对齐 16 列、`gzip mtime=0` 的字节确定性、`warning:` 段落清洗）。
//
// **注入面与 regen.py 一一对应**：假文件系统（三个 Path 命名空间 + `shutil.copy2/rmtree/move`，
// 读写两面 + `open`/`read_bytes`/`stat`/`resolve`/`glob`/`relative_to`）/
// 假 HTTP（`url` + `timeout` + 落点）/ 假子进程（`argv` + 超时 + cwd）/
// 假 which / 假 gzip（走真 deflate，`mtime=0`）/ 假时钟（冻结的 `time()`）/
// 假 environ / 假进程自身信息（`sys.executable` / `sys.argv[0]`）。
// 金标重放时 `GateEnv` 一律"全开"—— 走的是**注入的假件**，生产闸门由
// `assembly_test.go` 的哨兵单测单独钉（别在金标里验闸门）。
func TestGoldenRelease(t *testing.T) {
	// 与 cases.json 对账：改完 cases.json 记得同步改这里（少一条就是"用例被静默丢掉"）。
	const wantCases = 125

	cases, expected, err := golden.Load("release")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = expandReleaseCase(cases)
	// 允许差异清单必须**逐条写理由**（能改 Go 就别登记差异）
	allowed, err := golden.LoadAllowed("release")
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
		got := maskReleaseResult(runReleaseCase(t, c))
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenRelease(wantCanon, 1600), shortenRelease(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenRelease(text string, limit int) string {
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
//	① `live_expand(case, home)` —— 把用例里的 `<LIVE_HOME>` / `<REAL_HOME>` 展开成
//	   固定的 `/home/tester`（`cases.json` 的 `home` 字段）与**跑 regen 那台机器**的真 home；
//	② `_mask_obj(结果, home)` —— 把展开后的真值掩码回 `<LIVE_HOME>` / `<REAL_HOME>` → `<HOME>`。
//
// Go 侧必须**同样分成两步**（第一版把两步合成一步，于是"掩码之后才比"这条不成立：
// 用例里的 `default_root` 期望值变成 `/home/tester/…`，而金标那一侧是 `<HOME>/…` ——
// 少了 3 条 `form_*` 就是它）。
//
// **真 home 用什么的规则**（与 regen 的 `_mask` 同一条）：真 home 与固定 home 不同时，
// 它已经被掩码成 `<HOME>`（金标里不会出现真 home），所以 Go 侧只要把"展开后的真值"
// 掩回 `<HOME>` 即可 —— 这里用 `releaseHome()` 送进去，金标/验收都走同一条。
func releaseHome() string { return releaseGoldenHome }

// ── 假件 ────────────────────────────────────────────────────────────────────
//
// 字段名与顺序以 regen 侧为准：Go 侧多记一个字段 = 每条用例都红。

type relFake struct {
	files      map[string]string
	binaries   map[string][]byte
	dirs       map[string]bool
	glob       map[[2]string][]string
	unreadable map[string]bool
	unwritable map[string]bool

	environ    map[string]string
	proc       map[string]relProc
	procRaise  map[string]bool
	which      map[string]string
	http       map[string]string
	httpFail   map[string]bool
	downloads  map[string]string
	exe        string
	argv0      string
	statePath  string
	platform   string
	runRoot    string
	defRoot    string
	isDeferred bool

	calls []*pyjson.Object
}

type relProc struct {
	code           int
	stdout, stderr string
}

func (f *relFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

// callsAny 把 calls 折成 []any（金标载荷用）。
func (f *relFake) callsAny() []any {
	out := make([]any, 0, len(f.calls))
	for _, item := range f.calls {
		out = append(out, item)
	}
	return out
}

// ── FileSystem ─────────────────────────────────────────────────────────────

func (f *relFake) IsFile(path string) bool {
	f.record(pyjson.F("is_file", path))
	if f.unreadable[path] {
		return false
	}
	if _, present := f.files[path]; present {
		return true
	}
	_, present := f.binaries[path]
	return present
}

func (f *relFake) IsDir(path string) bool {
	f.record(pyjson.F("is_dir", path))
	return f.dirs[path]
}

func (f *relFake) Exists(path string) bool {
	f.record(pyjson.F("exists", path))
	if _, present := f.files[path]; present {
		return true
	}
	if _, present := f.binaries[path]; present {
		return true
	}
	return f.dirs[path]
}

func (f *relFake) StatSize(path string) (int64, bool) {
	f.record(pyjson.F("stat", path))
	if text, present := f.files[path]; present {
		return int64(len(text)), true
	}
	if data, present := f.binaries[path]; present {
		return int64(len(data)), true
	}
	return 0, false
}

func (f *relFake) ReadBytes(path string) ([]byte, error) {
	f.record(pyjson.F("read_bytes", path))
	if f.unreadable[path] {
		return nil, os.ErrPermission
	}
	if text, present := f.files[path]; present {
		return []byte(text), nil
	}
	if data, present := f.binaries[path]; present {
		return data, nil
	}
	return nil, os.ErrNotExist
}

// ReadZIP：按虚拟文件表回答"这个包打得开吗"（字节内容不进契约）。
func (f *relFake) ReadZIP(path string) ([]byte, error) {
	f.record(pyjson.F("read_zip", path))
	if body, present := f.binaries[path]; present {
		return body, nil
	}
	if body, present := f.files[path]; present {
		return []byte(body), nil
	}
	return nil, os.ErrNotExist
}

func (f *relFake) ReadText(path string) (string, error) {
	f.record(pyjson.F("read_text", path))
	if f.unreadable[path] {
		return "", os.ErrPermission
	}
	if text, present := f.files[path]; present {
		return text, nil
	}
	if data, present := f.binaries[path]; present {
		return string(data), nil
	}
	return "", os.ErrNotExist
}

func (f *relFake) WriteText(path string, text string) error {
	f.record(pyjson.F("write_text", path))
	if f.unwritable[path] {
		return os.ErrPermission
	}
	f.files[path] = text
	delete(f.binaries, path)
	return nil
}

func (f *relFake) WriteBytes(path string, data []byte) error {
	// **不记任何 calls**：gz 那一段的记账由 `Compress`（open + gzip）负责；
	// 参考实现在写完之后的 `read_bytes()` 才进契约（见 `BuildRepo`）。
	if f.unwritable[path] {
		return os.ErrPermission
	}
	copied := make([]byte, len(data))
	copy(copied, data)
	f.binaries[path] = copied
	delete(f.files, path)
	return nil
}

func (f *relFake) MkdirAll(path string) error {
	f.record(pyjson.F("mkdir", []any{path, true, true}))
	if f.unwritable[path] {
		return os.ErrPermission
	}
	// 与 regen 侧同形：逐级建目录（`parents=True`）。
	if path == "" {
		return nil
	}
	current := ""
	if strings.HasPrefix(path, "/") {
		current = "/"
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." {
			continue
		}
		if current == "/" {
			current = "/" + part
		} else if current == "" {
			current = part
		} else {
			current = current + "/" + part
		}
		f.dirs[current] = true
	}
	return nil
}

// MkdirTemp / RemoveTemp / DirExists：对应参考实现的 `tempfile.mkdtemp` /
// `shutil.rmtree` / 那次复读 —— **前两个不进 `calls`**，`DirExists` 也不进。
func (f *relFake) MkdirTemp(path string) error {
	f.dirs[path] = true
	return nil
}

func (f *relFake) RemoveTemp(path string) error {
	prefix := strings.TrimRight(path, "/") + "/"
	for key := range f.files {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.files, key)
		}
	}
	for key := range f.binaries {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.binaries, key)
		}
	}
	for key := range f.dirs {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.dirs, key)
		}
	}
	return nil
}

func (f *relFake) Compress(path string, data []byte) ([]byte, error) {
	// 参考实现那一步是 `gz_path.open("wb")` **然后** `gzip.GzipFile(...)`：
	// 两次记账，顺序也是契约。
	f.record(pyjson.F("open", []any{path, "wb"}))
	f.record(pyjson.F("gzip", []any{"", "wb", 0}))
	return data, nil
}

func (f *relFake) DirExists(path string) bool { return f.dirs[path] }

func (f *relFake) CopyFile(source, target string) error {
	f.record(pyjson.F("copy2", []any{source, target}))
	if data, present := f.binaries[source]; present {
		copied := make([]byte, len(data))
		copy(copied, data)
		f.binaries[target] = copied
		delete(f.files, target)
		return nil
	}
	if text, present := f.files[source]; present {
		f.files[target] = text
		delete(f.binaries, target)
		return nil
	}
	return os.ErrNotExist
}

func (f *relFake) Remove(path string) error {
	f.record(pyjson.F("unlink", path))
	if f.unwritable[path] {
		return os.ErrPermission
	}
	delete(f.files, path)
	delete(f.binaries, path)
	return nil
}

func (f *relFake) RemoveAll(path string) error {
	f.record(pyjson.F("rmtree", path))
	prefix := strings.TrimRight(path, "/") + "/"
	for key := range f.files {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.files, key)
		}
	}
	for key := range f.binaries {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.binaries, key)
		}
	}
	for key := range f.dirs {
		if key == path || strings.HasPrefix(key, prefix) {
			delete(f.dirs, key)
		}
	}
	return nil
}

func (f *relFake) Rename(source, target string) error {
	f.record(pyjson.F("rename", []any{source, target}))
	if data, present := f.binaries[source]; present {
		f.binaries[target] = data
		delete(f.binaries, source)
		return nil
	}
	if text, present := f.files[source]; present {
		f.files[target] = text
		delete(f.files, source)
		return nil
	}
	return os.ErrNotExist
}

func (f *relFake) Glob(root, pattern string) []string {
	f.record(pyjson.F("glob", []any{root, pattern}))
	out := []string{}
	out = append(out, f.glob[[2]string{root, pattern}]...)
	return out
}

// HasInstallManifest 复刻 `ci.read_manifest(root) is not None`。
//
// 记账与 regen 侧那次**`CI.read_manifest`** 对齐（**只有** `read_install_manifest` 一条）：
// 参考实现里它就是**一次调用** —— `is_file` 是它的内部动作，而 regen 侧的假
// `read_manifest` 把内部动作**收在自己里面**（`_fake_read_manifest` 直接查虚拟文件表，
// 不再记一次 `is_file`）。Go 侧跟着记 `is_file` 会把同一条调用摊成两倍
// （金标 `form_*` 8 例实测抓到）。
//
// 需要"文件在不在"这条**独立**判据的地方（`running_install_root`）走 `IsFile` ——
// 参考实现那处读的是 `(candidate / "install.json").is_file()`，两处判据本来就不同。
func (f *relFake) HasInstallManifest(root string) bool {
	f.record(pyjson.F("read_install_manifest", strings.TrimRight(root, "/")))
	path := strings.TrimRight(root, "/") + "/" + release.InstallManifestName
	body, present := f.files[path]
	if !present {
		return false
	}
	var parsed map[string]any
	return json.Unmarshal([]byte(strings.TrimPrefix(body, "\uFEFF")), &parsed) == nil
}

// IsInstallRoot 是 `HasInstallManifest` 的**不记账**版（包内偶发用途）。
func (f *relFake) IsInstallRoot(root string) bool {
	path := strings.TrimRight(root, "/") + "/" + release.InstallManifestName
	body, present := f.files[path]
	if !present {
		return false
	}
	var parsed map[string]any
	return json.Unmarshal([]byte(strings.TrimPrefix(body, "\uFEFF")), &parsed) == nil
}

// fsView 是文件表的可读快照（与 regen 的 `_fs_view()` 同形）。
func (f *relFake) fsView() *pyjson.Object {
	files := pyjson.NewObject()
	for _, key := range sortedRelKeys(f.files) {
		files.Set(key, f.files[key])
	}
	binaries := pyjson.NewObject()
	for _, key := range sortedRelKeys(f.binaries) {
		binaries.Set(key, "<"+strconv.Itoa(len(f.binaries[key]))+" 字节>")
	}
	dirs := make([]any, 0, len(f.dirs))
	for _, key := range sortedRelTrue(f.dirs) {
		dirs = append(dirs, key)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("files", files), pyjson.F("binaries", binaries), pyjson.F("dirs", dirs))
}

func sortedRelKeys[V any](table map[string]V) []string {
	out := make([]string, 0, len(table))
	for key := range table {
		out = append(out, key)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func sortedRelTrue(table map[string]bool) []string {
	out := make([]string, 0, len(table))
	for key, value := range table {
		if value {
			out = append(out, key)
		}
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// ── 其它原语 ───────────────────────────────────────────────────────────────

func (f *relFake) httpGet(url string, timeoutSeconds float64) (string, error) {
	f.record(pyjson.F("http_get", []any{url, timeoutSeconds}))
	if f.httpFail[url] {
		return "", os.ErrClosed
	}
	body, present := f.http[url]
	if !present {
		return "", os.ErrNotExist
	}
	return body, nil
}

// relConnectError 复刻参考实现里那个假异常类名（`FakeConnectError`）——
// `deps.ErrorType` 注入的就是它，两处必须同名字（否则冻的是假件的假设）。
type relConnectError struct{ URL string }

func (e relConnectError) Error() string { return "假的连接失败：" + e.URL }

// relNotExistError 复刻"参考实现抛 FileNotFoundError"那一档。
//
// **`deps.ErrorType` 是注入缝**（生产给归类名，金标注入参考实现真正会给出的那个类名）：
// 假 `Path.is_file()` / `read_bytes()` 在文件不在时抛的是 Python 的 `FileNotFoundError`，
// 所以 Go 侧那条"不存在 → 报打不开"的错误也要能归到同一个类名上 —— 否则
// `note` 会变成 `FakeConnectError: file does not exist`（金标 `stage_and_probe_*` 实测）。
type relNotExistError struct{ Path string }

func (e relNotExistError) Error() string { return "file does not exist: " + e.Path }

func (e relNotExistError) Unwrap() error { return os.ErrNotExist }

func (f *relFake) httpDownload(url, target string, timeoutSeconds float64) error {
	f.record(pyjson.F("http_download", []any{url, target, timeoutSeconds}))
	if f.httpFail[url] {
		return relConnectError{URL: url}
	}
	f.binaries[target] = []byte(f.downloads[url])
	delete(f.files, target)
	return nil
}

func (f *relFake) run(argv []string, options release.RunOptions) (*release.RunResult, error) {
	args := make([]any, 0, len(argv))
	for _, item := range argv {
		args = append(args, item)
	}
	key := strings.Join(argv, " ")
	// **`timeout` / `cwd` 照参考实现的调用点记，不是写死**：
	//
	//	`dpkg -f` / `dpkg -s`  → `timeout=300` / `cwd=None`
	//	`dpkg-scanpackages`（真子进程那条路）→ **不传 timeout**（null）/ `cwd=out`
	//
	// 第一版把 `cwd` 写死成 null，于是"扫描器必须在仓库根目录跑"这条**判据在 Go 侧
	// 恒等**（§10.4 第 137 条：复刻某一维的那一层不能是假件）。
	var timeout any
	if options.TimeoutSeconds > 0 {
		timeout = options.TimeoutSeconds
	}
	var directory any
	if options.Dir != "" {
		directory = options.Dir
	}
	// **键序也要照参考实现**：regen 侧那条平铺记录是
	// `{"run": …, "timeout": …, "cwd": …}` 先建、再被 `json.dumps(..., sort_keys=True)`
	// 排成 `cwd` / `run` / `timeout`；金标里的次序就是这个。
	f.record(pyjson.F("cwd", directory), pyjson.F("run", args), pyjson.F("timeout", timeout))
	if f.procRaise[key] {
		return nil, os.ErrNotExist
	}
	row := f.proc[key]
	return &release.RunResult{Code: row.code, Stdout: row.stdout, Stderr: row.stderr}, nil
}

func (f *relFake) dpkgHasPackage(name string) bool {
	dpkg := f.whichTool("dpkg")
	if dpkg == "" {
		return false
	}
	result, err := f.run([]string{dpkg, "-s", name}, release.RunOptions{TimeoutSeconds: 10})
	if err != nil || result == nil {
		return false
	}
	return result.Code == 0 && strings.Contains(result.Stdout, "Status: install ok installed")
}

// lookupInstallRoot 复刻生产实现那条缝（假件版：`absPath` 就是原样去重）。
func (f *relFake) lookupInstallRoot(inputs []string, environ func(string) string) []string {
	out := []string{}
	for _, raw := range append(append([]string{}, inputs...), environ("DEPLOYFIX_ROOT")) {
		if raw == "" {
			continue
		}
		out = append(out, raw)
	}
	return out
}

func (f *relFake) whichTool(name string) string {
	f.record(pyjson.F("which", name))
	return f.which[name]
}

// relErrorType 复刻 `type(exc).__name__` 的注入侧：参考实现那几处会抛的类名
// 只有 `FakeConnectError`（假 HTTP）与 `FileNotFoundError`（路径不存在）两档。
func relErrorType(err error) string {
	if err != nil && errors.Is(err, os.ErrNotExist) {
		return "FileNotFoundError"
	}
	return "FakeConnectError"
}

func (f *relFake) time() float64 {
	f.record(pyjson.F("time", frozenNow))
	return frozenNow
}

// gmTime / strftime 也**进 calls**：参考实现那两处是 `time.gmtime()` 与
// `time.strftime(fmt, …)` —— 它们同样是"读时钟"，契约里要看得见。
func (f *relFake) gmTime() time.Time {
	f.record(pyjson.F("gmtime", nil))
	return time.Unix(int64(frozenNow), 0).UTC()
}

func (f *relFake) strftime(format string, _ time.Time) string {
	f.record(pyjson.F("strftime", format))
	return strftimeFrozen(format)
}

// deps 组装注入面（`GateEnv` 全开 —— 金标重放走假件，闸门由装配守卫单独钉）。
func (f *relFake) deps() release.Deps {
	return release.Deps{
		FS:                 f,
		HTTPGet:            f.httpGet,
		HTTPDownload:       f.httpDownload,
		Environ:            func(name string) string { return f.environ[name] },
		Time:               f.time,
		GMTime:             f.gmTime,
		Strftime:           f.strftime,
		Sleep:              func(float64) {},
		PlatformKey:        func() string { return f.platform },
		Executable:         func() string { return f.exe },
		Argv0:              func() string { return f.argv0 },
		DefaultInstallRoot: func() string { return f.defRoot },
		LookupInstallRoot:  f.lookupInstallRoot,
		Which:              f.whichTool,
		ErrorType:          relErrorType,
		DpkgHasPackage:     f.dpkgHasPackage,
		Run:                f.run,
		GateEnv:            func(string) string { return "1" },
	}
}

// 冻结的时钟 / 时间（与 regen 侧的常量逐字一致）。
const (
	frozenNow   = 1758370000.0
	frozenStamp = "2026-09-20T12:00:00Z"
	frozenDate  = "Sat, 20 Sep 2026 12:00:00 +0000"
)

func strftimeFrozen(format string) string {
	if format == "%Y-%m-%dT%H:%M:%SZ" {
		return frozenStamp
	}
	if format == "%a, %d %b %Y %H:%M:%S +0000" {
		return frozenDate
	}
	return format
}

func newRelFake(c *pyjson.Object) *relFake {
	f := &relFake{
		files: map[string]string{}, binaries: map[string][]byte{}, dirs: map[string]bool{},
		glob: map[[2]string][]string{}, unreadable: map[string]bool{}, unwritable: map[string]bool{},
		environ: map[string]string{}, proc: map[string]relProc{}, procRaise: map[string]bool{},
		which: map[string]string{}, http: map[string]string{}, httpFail: map[string]bool{},
		downloads:  map[string]string{},
		exe:        "/fake/bin/DeployFix",
		argv0:      "/fake/bin/DeployFix",
		statePath:  "/fake/home/update.json",
		platform:   "linux-x86_64",
		defRoot:    "/fake/default-root",
		isDeferred: false,
	}
	if table := golden.Obj(golden.Value(c, "fs")); table != nil {
		if files := golden.Obj(golden.Value(table, "files")); files != nil {
			for _, field := range files.Fields() {
				f.files[field.Key] = asRelString(field.Value)
			}
		}
		if binaries := golden.Obj(golden.Value(table, "binaries")); binaries != nil {
			for _, field := range binaries.Fields() {
				f.binaries[field.Key] = []byte(asRelString(field.Value))
			}
		}
		for _, raw := range golden.Arr(table, "dirs") {
			f.dirs[asRelString(raw)] = true
		}
		for _, raw := range golden.Arr(table, "glob") {
			triple := relArrOf(raw)
			if len(triple) != 3 {
				continue
			}
			items := []string{}
			for _, hit := range relArrOf(triple[2]) {
				items = append(items, asRelString(hit))
			}
			f.glob[[2]string{asRelString(triple[0]), asRelString(triple[1])}] = items
		}
		for _, raw := range golden.Arr(table, "unreadable") {
			f.unreadable[asRelString(raw)] = true
		}
		for _, raw := range golden.Arr(table, "unwritable") {
			f.unwritable[asRelString(raw)] = true
		}
	}
	f.environ = relStringTable(c, "environ")
	f.which = relStringTable(c, "which")
	f.http = relStringTable(c, "http")
	f.downloads = relStringTable(c, "downloads")
	if table := golden.Obj(golden.Value(c, "proc")); table != nil {
		for _, field := range table.Fields() {
			row := golden.Obj(field.Value)
			if row == nil {
				continue
			}
			f.proc[field.Key] = relProc{code: int(golden.Int(row, "rc")),
				stdout: golden.Str(row, "stdout"), stderr: golden.Str(row, "stderr")}
		}
	}
	for _, raw := range golden.Arr(c, "proc_raise") {
		f.procRaise[asRelString(raw)] = true
	}
	for _, raw := range golden.Arr(c, "http_fail") {
		f.httpFail[asRelString(raw)] = true
	}
	if value := golden.Str(c, "exe"); value != "" {
		f.exe = value
	}
	if value := golden.Str(c, "argv0"); value != "" {
		f.argv0 = value
	}
	if value := golden.Str(c, "state_path"); value != "" {
		f.statePath = value
	}
	if value := golden.Str(c, "platform_key"); value != "" {
		f.platform = value
	}
	f.runRoot = golden.Str(c, "running_root")
	if value := golden.Str(c, "default_root"); value != "" {
		f.defRoot = value
	}
	f.isDeferred = golden.Bool(c, "is_deferred")
	return f
}

func relStringTable(c *pyjson.Object, key string) map[string]string {
	out := map[string]string{}
	table := golden.Obj(golden.Value(c, key))
	if table == nil {
		return out
	}
	for _, field := range table.Fields() {
		out[field.Key] = asRelString(field.Value)
	}
	return out
}

func relArrOf(value any) []any {
	return golden.Arr(pyjson.NewObjectFrom(pyjson.F("v", value)), "v")
}

func asRelString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// relEntry 把平台表里存的那一份取出来（生产实现存的是**指针** —— 假件必须同形，
// 否则"表里到底是什么"这条隐式约定会在两侧悄悄分叉）。
func relEntry(value any) release.PackageEntry {
	switch typed := value.(type) {
	case release.PackageEntry:
		return typed
	case *release.PackageEntry:
		if typed != nil {
			return *typed
		}
	}
	return release.PackageEntry{}
}

func relObj(c *pyjson.Object, key string) *pyjson.Object {
	obj := golden.Obj(golden.Value(c, key))
	if obj == nil {
		return pyjson.NewObject()
	}
	return obj
}

func relFloatOr(c *pyjson.Object, key string, fallback float64) float64 {
	value := golden.Value(c, key)
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed
		}
	case float64:
		return typed
	}
	return fallback
}

// relCase 把结果与 `calls` 折成一条金标行（`result == nil` 表示"这一条必须报错"）。
func relCase(f *relFake, result *pyjson.Object) *pyjson.Object {
	if result == nil {
		result = pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", f.callsAny()))
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────
func runReleaseCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	fake := newRelFake(c)
	engine := fake.deps()
	switch fn := golden.Str(c, "fn"); fn {
	case "format_of":
		results := []any{}
		for _, raw := range golden.Arr(c, "names") {
			text := asRelString(raw)
			results = append(results, []any{text, release.FormatOf(text)})
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("results", results)))

	case "parse_version":
		results := []any{}
		for _, raw := range golden.Arr(c, "versions") {
			text := asRelString(raw)
			parts := release.ParseVersion(text)
			numbers := []any{}
			for _, item := range parts {
				numbers = append(numbers, item)
			}
			results = append(results, []any{text, numbers})
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("results", results)))

	case "is_newer":
		results := []any{}
		for _, raw := range golden.Arr(c, "pairs") {
			pair := relArrOf(raw)
			if len(pair) != 2 {
				continue
			}
			candidate, current := asRelString(pair[0]), asRelString(pair[1])
			results = append(results, []any{candidate, current,
				release.IsNewer(candidate, current)})
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("results", results)))

	case "package_entry_roundtrip":
		results := []any{}
		for _, raw := range golden.Arr(c, "entries") {
			row := golden.Obj(raw)
			if row == nil {
				continue
			}
			platform := golden.Str(row, "platform")
			entry := release.PackageEntryFromDict(platform, relObj(row, "data"))
			payload := entry.ToDict()
			again := release.PackageEntryFromDict(platform, payload)
			results = append(results, pyjson.NewObjectFrom(
				pyjson.F("platform", entry.Platform),
				pyjson.F("payload", payload),
				pyjson.F("roundtrip", again.ToDict())))
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("results", results)))

	case "manifest_to_dict":
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("payload",
			release.ManifestFromDict(relObj(c, "manifest")).ToDict())))

	case "manifest_from_dict":
		manifest := release.ManifestFromDict(relObj(c, "manifest"))
		packages := pyjson.NewObject()
		for _, field := range manifest.Packages.Fields() {
			packages.Set(field.Key, relEntry(field.Value).ToDict())
		}
		variants := pyjson.NewObject()
		for _, field := range manifest.Variants.Fields() {
			table, _ := field.Value.(*pyjson.Object)
			items := pyjson.NewObject()
			if table != nil {
				for _, item := range table.Fields() {
					items.Set(item.Key, relEntry(item.Value).ToDict())
				}
			}
			variants.Set(field.Key, items)
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("version", manifest.Version), pyjson.F("channel", manifest.Channel),
			pyjson.F("base_url", manifest.BaseURL), pyjson.F("min_version", manifest.MinVersion),
			pyjson.F("packages", packages), pyjson.F("variants", variants)))

	case "package_for":
		manifest := release.ManifestFromDict(relObj(c, "manifest"))
		results := []any{}
		for _, raw := range golden.Arr(c, "queries") {
			row := golden.Obj(raw)
			if row == nil {
				continue
			}
			platform := golden.Str(row, "platform")
			format := golden.Str(row, "format")
			entry, found := manifest.PackageFor(platform, format)
			var payload any
			if found {
				payload = entry.ToDict()
			}
			results = append(results, pyjson.NewObjectFrom(
				pyjson.F("platform", platform), pyjson.F("format", format),
				pyjson.F("found", found), pyjson.F("entry", payload)))
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("results", results)))

	case "available_formats":
		manifest := release.ManifestFromDict(relObj(c, "manifest"))
		results := []any{}
		for _, raw := range golden.Arr(c, "platforms") {
			platform := asRelString(raw)
			names := []any{}
			for _, item := range manifest.AvailableFormats(platform) {
				names = append(names, item)
			}
			results = append(results, []any{platform, names})
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("results", results)))

	case "write_manifest":
		manifest := release.ManifestFromDict(relObj(c, "manifest"))
		path := golden.Str(c, "path")
		if _, err := release.WriteManifest(engine, manifest, path); err != nil {
			return relCase(fake, nil)
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("path", path), pyjson.F("fs", fake.fsView())))

	case "read_manifest":
		manifest, err := release.ReadManifestFile(engine, golden.Str(c, "path"))
		if err != nil {
			return relCase(fake, nil)
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("payload", manifest.ToDict())))

	case "update_from_manifest":
		manifest := release.ManifestFromDict(relObj(c, "manifest"))
		info := release.UpdateFromManifest(manifest, golden.Str(c, "current"),
			golden.Str(c, "platform"), golden.Str(c, "format"))
		var payload, summary any
		if info != nil {
			payload = info.ToDict()
			summary = info.Summary()
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("info", payload), pyjson.F("summary", summary)))

	case "manifest_url":
		config := relObj(c, "config")
		var configPtr *pyjson.Object
		if golden.Has(c, "config") {
			configPtr = config
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("url", release.ManifestURL(configPtr)),
			pyjson.F("enabled", release.IsEnabled(configPtr))))

	case "last_check":
		var configPtr *pyjson.Object
		if golden.Has(c, "config") {
			configPtr = relObj(c, "config")
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("state", release.LastCheck(engine, configPtr))))

	case "check_update":
		var configPtr *pyjson.Object
		if golden.Has(c, "config") {
			configPtr = relObj(c, "config")
		}
		opts := release.CheckUpdateOptions{
			Current:     golden.Str(c, "current"),
			PlatformKey: golden.Str(c, "platform"),
			TTLSeconds:  relFloatOr(c, "ttl_s", 0),
			HasTTL:      golden.Has(c, "ttl_s"),
			Force:       golden.Bool(c, "force"),
			Timeout:     relFloatOr(c, "timeout", 3.0),
			Format:      golden.Str(c, "format"),
		}
		info, err := release.CheckUpdate(engine, configPtr, opts)
		if err != nil && !release.IsGateClosed(err) {
			return relCase(fake, nil)
		}
		var payload any
		if info != nil {
			payload = info.ToDict()
		}
		var state any
		if text, present := fake.files[fake.statePath]; present {
			if parsed, decodeErr := pyjson.Decode([]byte(text)); decodeErr == nil {
				state = parsed
			}
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("info", payload), pyjson.F("state", state),
			pyjson.F("fs", fake.fsView())))

	case "update_info_summary":
		info := relInfo(relObj(c, "info"))
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("summary", info.Summary())))

	case "apply_result_summary":
		result := relApplyResult(relObj(c, "result"))
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("summary", result.Summary()), pyjson.F("payload", result.ToDict())))

	case "installation_form":
		root := golden.Str(c, "root")
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("form", release.InstallationForm(engine, root))))

	case "running_install_root":
		found := release.RunningInstallRoot(engine)
		var root any
		if found != "" {
			root = found
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("root", root)))

	case "dpkg_has_package":
		name := golden.Str(c, "name")
		if name == "" {
			name = "deployfix"
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("installed", release.DpkgHasPackage(engine, name))))

	case "sha256_file":
		digest, err := release.SHA256Of(engine, golden.Str(c, "path"))
		if err != nil {
			return relCase(fake, nil)
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("digest", digest)))

	case "verify_package":
		ok, detail := release.VerifyPackage(engine, golden.Str(c, "path"),
			golden.Str(c, "sha256"))
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("ok", ok), pyjson.F("detail", detail)))

	case "download_package":
		info := relInfo(relObj(c, "info"))
		path, detail := release.DownloadPackage(engine, info, golden.Str(c, "out"),
			relFloatOr(c, "timeout", 300.0), nil)
		var payload any
		if path != "" {
			payload = path
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("path", payload), pyjson.F("detail", detail),
			pyjson.F("fs", fake.fsView())))

	case "stage_and_probe":
		var runner func([]string) string
		if golden.Has(c, "runner") {
			output := golden.Str(c, "output")
			runner = func([]string) string { return output }
		}
		staging, version, note := release.StageAndProbe(engine, golden.Str(c, "package"),
			runner, int(golden.Int(c, "timeout")))
		var payload any
		if staging != "" {
			payload = staging
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("staging", payload), pyjson.F("version", version),
			pyjson.F("note", note)))

	case "publish":
		opts := release.PublishOptions{
			Version:     golden.Str(c, "version"),
			BaseURL:     golden.Str(c, "base_url"),
			PlatformKey: golden.Str(c, "platform"),
			Channel:     golden.Str(c, "channel"),
			Notes:       golden.Str(c, "notes"),
			MinVersion:  golden.Str(c, "min_version"),
			FileCount:   golden.Int(c, "file_count"),
			Format:      golden.Str(c, "format"),
			ReleasedAt:  frozenStamp,
		}
		if golden.Has(c, "merge_existing") {
			opts.MergeExisting = golden.Bool(c, "merge_existing")
			opts.HasMerge = true
		}
		result, err := release.Publish(engine, golden.Str(c, "artifact"),
			golden.Str(c, "out"), opts)
		if err != nil {
			t.Logf("DEBUGPUBLISH %s: %T %v", golden.Str(c, "id"), err, err)
			return relCase(fake, nil)
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("manifest", result.Manifest.ToDict()),
			pyjson.F("path", result.ManifestPath),
			pyjson.F("target", result.TargetPath),
			pyjson.F("fs", fake.fsView())))

	case "control_fields":
		fields, _, err := release.ControlFields(engine, golden.Str(c, "deb"))
		if err != nil {
			return relCase(fake, nil)
		}
		table := pyjson.NewObject()
		for _, key := range relSortedKeys(fields) {
			table.Set(key, fields[key])
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("fields", table)))

	case "deb_file_name":
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("name", release.DebFileName(engine, golden.Str(c, "deb")))))

	case "pool_path":
		component := golden.Str(c, "component")
		if component == "" {
			component = release.DefaultComponent
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("path",
			release.PoolPath(golden.Str(c, "deb"), component, golden.Str(c, "name")))))

	case "packages_entry":
		component := golden.Str(c, "component")
		if component == "" {
			component = release.DefaultComponent
		}
		entry, err := release.PackagesEntry(engine, golden.Str(c, "deb"), component)
		if err != nil {
			return relCase(fake, nil)
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("entry", entry)))

	case "guess_arch":
		debs := []string{}
		for _, raw := range golden.Arr(c, "debs") {
			debs = append(debs, asRelString(raw))
		}
		arch, err := release.GuessArch(engine, debs)
		if err != nil {
			return relCase(fake, nil)
		}
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("arch", arch)))

	case "release_text":
		suite := relStrOr(c, "suite", release.DefaultSuite)
		component := relStrOr(c, "component", release.DefaultComponent)
		origin := relStrOr(c, "origin", release.DefaultOrigin)
		label := relStrOr(c, "label", release.DefaultLabel)
		description := relStrOr(c, "description", release.DefaultDescription)
		hashes := relObj(c, "hashes")
		text := release.ReleaseTextWithDate(engine, suite, component, golden.Str(c, "arch"),
			hashes, origin, label, description)
		return relCase(fake, pyjson.NewObjectFrom(pyjson.F("text", text)))

	case "clean_index":
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("text", release.CleanIndex(golden.Str(c, "output")))))

	case "build_repo":
		debs := []string{}
		for _, raw := range golden.Arr(c, "debs") {
			debs = append(debs, asRelString(raw))
		}
		opts := release.DefaultRepoOptions()
		opts.Suite = relStrOr(c, "suite", release.DefaultSuite)
		opts.Component = relStrOr(c, "component", release.DefaultComponent)
		if golden.Has(c, "clean") {
			opts.Clean = golden.Bool(c, "clean")
			opts.HasClean = true
		}
		// 参考实现那处 `runner = (lambda argv: (0, output)) if case.get("runner") else None`
		// —— 走 runner 与走真子进程在 `calls` 里是**两种形状**（`timeout` / `cwd`），
		// 所以这条缝必须照搬（§10.4 第 138 条）。
		if golden.Has(c, "runner") {
			output := golden.Str(c, "output")
			opts.Runner = func([]string) (int, string) { return 0, output }
		}
		result, err := release.BuildRepo(engine, debs, golden.Str(c, "out"), opts)
		if err != nil {
			return relCase(fake, nil)
		}
		payload := result.ToDict(engine)
		steps := []any{}
		for _, item := range result.Steps {
			steps = append(steps, item)
		}
		payload.Set("steps", steps)
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("result", payload), pyjson.F("fs", fake.fsView())))

	case "readme_text":
		result := &release.RepoResult{
			Path:      golden.Str(c, "path"),
			Suite:     relStrOr(c, "suite", release.DefaultSuite),
			Component: relStrOr(c, "component", release.DefaultComponent),
			Arch:      golden.Str(c, "arch"),
			Packages:  golden.StrList(c, "packages"),
			Versions:  golden.StrList(c, "versions"),
		}
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("text", release.ReadmeText(result))))

	case "inspect_repo":
		return relCase(fake, pyjson.NewObjectFrom(
			pyjson.F("payload", release.InspectRepo(engine, golden.Str(c, "path")))))

	case "constants":
		// 常量表不碰机器 → `calls` 必须为空表（与 regen 侧 `_c_constants` 对齐）。
		return pyjson.NewObjectFrom(
			pyjson.F("result", constantsRelease()),
			pyjson.F("calls", []any{}))

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

func relSortedKeys(table map[string]string) []string {
	return sortedRelKeys(table)
}

func relStrOr(c *pyjson.Object, key string, fallback string) string {
	if !golden.Has(c, key) {
		return fallback
	}
	return golden.Str(c, key)
}

func relInfo(row *pyjson.Object) *release.UpdateInfo {
	channel := golden.Str(row, "channel")
	if channel == "" {
		channel = release.DefaultChannel
	}
	return &release.UpdateInfo{
		Current:   golden.Str(row, "current"),
		Available: golden.Str(row, "available"),
		Channel:   channel,
		Platform:  golden.Str(row, "platform"),
		URL:       golden.Str(row, "url"),
		SHA256:    golden.Str(row, "sha256"),
		SizeBytes: golden.Int(row, "size_bytes"),
		Notes:     golden.Str(row, "notes"),
		Required:  golden.Bool(row, "required"),
		Format:    golden.Str(row, "format"),
	}
}

func relApplyResult(row *pyjson.Object) release.UpdateApplyResult {
	return release.UpdateApplyResult{
		Package:       golden.Str(row, "package"),
		Root:          golden.Str(row, "root"),
		Applied:       golden.Bool(row, "applied"),
		VersionBefore: golden.Str(row, "version_before"),
		VersionAfter:  golden.Str(row, "version_after"),
		Cleaned:       golden.StrList(row, "cleaned"),
		Steps:         golden.StrList(row, "steps"),
		Error:         golden.Str(row, "error"),
		Pending:       golden.Str(row, "pending"),
		Delegate:      golden.Str(row, "delegate"),
	}
}

// constantsRelease 走**生产的那一份**常量表（测试不许自己造一张表 ——
// 那样测的是"测试自己的表"，生产改错了也照样绿）。
func constantsRelease() *pyjson.Object { return release.Constants() }
