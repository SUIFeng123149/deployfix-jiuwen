package linux_test

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/install/linux"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/pyjson"
)

// `linux_package` 金标重放（P4 第二块）。
//
// 冻的是【判据 → 参考实现 → 冻住的是什么】，逐条见 `testdata/golden/linux_package/regen.py`
// 文件头的表：`.deb` 的 `control` 字节形状（**`Depends:` 恒空** / `Architecture` / `Suggests`）、
// Debian 架构名与产物平台词表**两套**、`.deb`/AppImage 的 argv 与落点（**命名只认 artifacts**）、
// staging / AppDir 的树形状与枚举顺序、AppImage 的权限归一化与 ELF 偏移、runtime 取用与
// sha256 拒绝、zip 条目顺序与权限位、`bundle.json` 键序与树哈希、干净环境自检的 env 白名单。
//
// **注入面与 regen.py 一一对应**：假 `Path`（读**写**两面 + `cwd`/`home` + 枚举顺序）/
// 假 `shutil`（which / copy2 / rmtree / copyfileobj）/ 假 `subprocess.run`
// （argv + timeout + cwd + env 逐字进 calls）/ 假 `tempfile.mkdtemp` / 假 `platform` /
// 假 `os`（environ.get）/ 假 `_http_get_bytes` 与假 fetcher / 假 `zipfile`（只记条目名与
// 元数据，**不真打包**）/ 假时钟（**localtime 钉成 UTC**，免得金标随构建机时区漂移）。
// 生产闸门一律"全开"—— 金标重放走的是**注入的假件**，生产闸门由 `assembly_test.go`
// 与 `internal/packaging/build_assembly_test.go` 的哨兵单测单独钉（别在金标里验闸门）。
func TestGoldenLinuxPackage(t *testing.T) {
	const wantCases = 91

	cases, expected, err := golden.Load("linux_package")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	cases = replaceLinuxPackageHome(cases)
	// 允许差异清单必须**逐条写理由**（能改 Go 就别登记差异）
	allowed, err := golden.LoadAllowed("linux_package")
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
		got := runLinuxPackageCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		compareLinuxPackageCase(t, id, got, want)
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

// compareLinuxPackageCase 逐条对账：**先比 calls**（照发生顺序逐条比），再比 result。
//
// 分开比是为了让诊断落在**第一个分歧的那一条调用**上（整段 canonical 串对不上时，
// 读日志的人得自己找是哪一步开始歪的）。
func compareLinuxPackageCase(t *testing.T, id string, got, want *pyjson.Object) {
	t.Helper()
	gotCalls := golden.Arr(got, "calls")
	wantCalls := golden.Arr(want, "calls")
	if len(gotCalls) != len(wantCalls) {
		t.Errorf("%s：calls 条数不同 Go=%d 参考=%d\n  Go  [%d..]: %s\n  参考[%d..]: %s",
			id, len(gotCalls), len(wantCalls),
			len(gotCalls), shortenLinuxPackage(canonList(gotCalls, len(gotCalls)-3), 700),
			len(wantCalls), shortenLinuxPackage(canonList(wantCalls, len(wantCalls)-3), 700))
		return
	}
	for index := range wantCalls {
		gotCanon := pyjson.CanonicalString(gotCalls[index])
		wantCanon := pyjson.CanonicalString(wantCalls[index])
		if gotCanon != wantCanon {
			t.Errorf("%s：第 %d 条调用不一致\n  参考: %s\n  Go  : %s\n  （前面 %d 条一致；上一条: %s）",
				id, index+1, shortenLinuxPackage(wantCanon, 400),
				shortenLinuxPackage(gotCanon, 400), index, previousCall(wantCalls, index))
			return
		}
	}
	gotResult := golden.Value(got, "result")
	wantResult := golden.Value(want, "result")
	gotCanon := pyjson.CanonicalString(gotResult)
	wantCanon := pyjson.CanonicalString(wantResult)
	if gotCanon != wantCanon {
		t.Errorf("%s：result 不一致（calls 全一致）\n  参考: %s\n  Go  : %s", id,
			shortenLinuxPackage(wantCanon, 2000), shortenLinuxPackage(gotCanon, 2000))
	}
}

func canonList(items []any, from int) string {
	if from < 0 {
		from = 0
	}
	parts := make([]string, 0, len(items)-from)
	for _, item := range items[from:] {
		parts = append(parts, pyjson.CanonicalString(item))
	}
	return strings.Join(parts, "\n")
}

func previousCall(items []any, index int) string {
	if index == 0 {
		return "（这是第一条）"
	}
	return shortenLinuxPackage(pyjson.CanonicalString(items[index-1]), 200)
}

func shortenLinuxPackage(text string, limit int) string {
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
func replaceLinuxPackageHome(cases *pyjson.Object) *pyjson.Object {
	return replaceLinuxPackageObject(cases, 0)
}

func replaceLinuxPackageText(text string) string {
	return strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>",
		"<LIVE_TMP>", "/tmp/deployfix-work").Replace(text)
}

func replaceLinuxPackageObject(value any, depth int) *pyjson.Object {
	if depth > 12 {
		return nil
	}
	obj, ok := value.(*pyjson.Object)
	if !ok {
		return nil
	}
	out := pyjson.NewObject()
	for _, field := range obj.Fields() {
		out.Set(replaceLinuxPackageText(field.Key),
			replaceLinuxPackageAny(field.Value, depth+1))
	}
	return out
}

func replaceLinuxPackageAny(value any, depth int) any {
	switch typed := value.(type) {
	case string:
		return replaceLinuxPackageText(typed)
	case *pyjson.Object:
		return replaceLinuxPackageObject(typed, depth+1)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, replaceLinuxPackageAny(item, depth+1))
		}
		return out
	}
	return value
}

// ── 假件 ────────────────────────────────────────────────────────────────────
//
// 每一个假件的记录形状**必须与 regen.py 的 `rec(...)` 逐字段一致**：
// `{op: 单值}` 或 `{op: [多值]}`；`calls` 的**条数与顺序**都是契约。

type fakeNode struct {
	kind  string // "file" | "dir"
	data  []byte
	text  string
	mode  int
	size  int
	mtime float64
}

type pkgFake struct {
	calls []*pyjson.Object

	nodes    map[string]*fakeNode
	order    []string
	cwd      string
	home     string
	symlinks map[string]bool

	which     map[string]string
	runs      map[string]*pyjson.Object
	runFail   map[string]bool
	fetch     map[string]string
	fetchFail map[string]bool
	tempdir   string
	zips      map[string]*[]any
	executab  string

	machine string
	system  string
	env     map[string]string
	now     float64
}

func (f *pkgFake) rec(op string, payload ...any) {
	switch len(payload) {
	case 0:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, true)))
	case 1:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, payload[0])))
	default:
		f.calls = append(f.calls, pyjson.NewObjectFrom(pyjson.F(op, payload)))
	}
}

func (f *pkgFake) putDir(target string) {
	if _, ok := f.nodes[target]; ok {
		return
	}
	f.nodes[target] = &fakeNode{kind: "dir", mode: 0o40755}
	f.order = append(f.order, target)
}

func (f *pkgFake) putFile(target string, data []byte, mode int, mtime float64, size *int) {
	node := &fakeNode{kind: "file", data: data, mode: mode, mtime: mtime, size: len(data)}
	if size != nil {
		node.size = *size
	}
	f.nodes[target] = node
	if !containsString(f.order, target) {
		f.order = append(f.order, target)
	}
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// loadFS 复刻 regen.py 的 `_load_fs`。
func (f *pkgFake) loadFS(spec *pyjson.Object) {
	f.nodes = map[string]*fakeNode{}
	f.order = []string{}
	f.cwd = "/repo"
	f.home = "/home/tester"
	f.symlinks = map[string]bool{}
	if spec == nil {
		return
	}
	if value := golden.Str(spec, "cwd"); value != "" {
		f.cwd = value
	}
	if value := golden.Str(spec, "home"); value != "" {
		f.home = value
	}
	for _, item := range golden.StrList(spec, "symlinks") {
		f.symlinks[item] = true
	}
	for _, item := range golden.StrList(spec, "dirs") {
		f.putDir(item)
	}
	files := golden.Obj(golden.Value(spec, "files"))
	if files == nil {
		return
	}
	for _, field := range files.Fields() {
		meta := golden.Obj(field.Value)
		var data []byte
		if meta != nil && golden.Has(meta, "data_hex") {
			decoded, err := hex.DecodeString(golden.Str(meta, "data_hex"))
			if err == nil {
				data = decoded
			}
		} else if meta != nil && golden.Has(meta, "text") {
			data = []byte(golden.Str(meta, "text"))
		}
		mode := 0o100644
		if meta != nil && golden.Has(meta, "mode") {
			mode = int(golden.Int(meta, "mode"))
		}
		var size *int
		if meta != nil && golden.Has(meta, "size") {
			value := int(golden.Int(meta, "size"))
			size = &value
		}
		mtime := 0.0
		if meta != nil && golden.Has(meta, "mtime") {
			mtime = caseFloat(meta, "mtime", 0)
		}
		text := ""
		if meta != nil {
			text = golden.Str(meta, "text")
		}
		f.putFile(field.Key, data, mode, mtime, size)
		f.nodes[field.Key].text = text
	}
}

func caseFloat(c *pyjson.Object, key string, fallback float64) float64 {
	switch value := golden.Value(c, key).(type) {
	case json.Number:
		if parsed, err := value.Float64(); err == nil {
			return parsed
		}
	case float64:
		return value
	case int64:
		return float64(value)
	case int:
		return float64(value)
	}
	return fallback
}

// fnmatch 复刻 Python `fnmatch.fnmatch` 的两条通配（`*` 跨 `/`、`?` 一个字符）。
//
// Go 的 `path.Match` **不跨 `/`**，直接用会让 `rglob("*")` 一条都匹配不上。
func fnmatch(pattern string, name string) bool {
	var builder strings.Builder
	builder.WriteString("^")
	for _, char := range pattern {
		switch char {
		case '*':
			builder.WriteString(".*")
		case '?':
			builder.WriteString(".")
		default:
			builder.WriteString(regexp.QuoteMeta(string(char)))
		}
	}
	builder.WriteString("$")
	matched, err := regexp.MatchString(builder.String(), name)
	return err == nil && matched
}

// ── linux.PathFS ────────────────────────────────────────────────────────────

type linuxFS struct{ f *pkgFake }

func (w linuxFS) IsFile(target string) bool {
	w.f.rec("is_file", target)
	node, ok := w.f.nodes[target]
	return ok && node.kind == "file"
}

func (w linuxFS) IsDir(target string) bool {
	w.f.rec("is_dir", target)
	node, ok := w.f.nodes[target]
	return ok && node.kind == "dir"
}

func (w linuxFS) Exists(target string) bool {
	w.f.rec("exists", target)
	_, ok := w.f.nodes[target]
	return ok
}

func (w linuxFS) IsSymlink(target string) bool {
	w.f.rec("is_symlink", target)
	return w.f.symlinks[target]
}

func (w linuxFS) Stat(target string) (linux.FileStat, error) {
	w.f.rec("stat", target)
	node, ok := w.f.nodes[target]
	if !ok {
		return linux.FileStat{}, os.ErrNotExist
	}
	return linux.FileStat{Size: int64(node.size), Mode: node.mode, Mtime: node.mtime}, nil
}

func (w linuxFS) ReadText(target string) (string, error) {
	w.f.rec("read_text", target)
	node, ok := w.f.nodes[target]
	if !ok || node.kind != "file" {
		return "", os.ErrNotExist
	}
	return node.text, nil
}

func (w linuxFS) ReadBytes(target string) ([]byte, error) {
	w.f.rec("read_bytes", target)
	node, ok := w.f.nodes[target]
	if !ok || node.kind != "file" {
		return nil, os.ErrNotExist
	}
	return append([]byte{}, node.data...), nil
}

func (w linuxFS) OpenRead(target string) (linux.FileHandle, error) {
	w.f.rec("open", target, "rb")
	node, ok := w.f.nodes[target]
	if !ok || node.kind != "file" {
		return nil, os.ErrNotExist
	}
	return &fakeHandle{f: w.f, path: target, data: append([]byte{}, node.data...),
		mode: node.mode}, nil
}

func (w linuxFS) OpenWrite(target string) (linux.FileHandle, error) {
	w.f.rec("open", target, "wb")
	mode := 0o100644
	if node, ok := w.f.nodes[target]; ok {
		mode = node.mode
	}
	w.f.putFile(target, []byte{}, mode, 0, nil)
	return &fakeHandle{f: w.f, path: target, mode: mode}, nil
}

func (w linuxFS) Rglob(root string, pattern string) []string {
	w.f.rec("rglob", root, pattern)
	prefix := strings.TrimRight(root, "/") + "/"
	out := []string{}
	for _, item := range w.f.order {
		if !strings.HasPrefix(item, prefix) {
			continue
		}
		if fnmatch(pattern, item[len(prefix):]) {
			out = append(out, item)
		}
	}
	return out
}

func (w linuxFS) Glob(base string, pattern string) []string {
	w.f.rec("glob", base, pattern)
	prefix := strings.TrimRight(base, "/") + "/"
	out := []string{}
	for _, item := range w.f.order {
		if !strings.HasPrefix(item, prefix) {
			continue
		}
		rel := item[len(prefix):]
		if strings.Contains(rel, "/") {
			continue
		}
		if fnmatch(pattern, rel) {
			out = append(out, item)
		}
	}
	sortStrings(out)
	return out
}

func (w linuxFS) Resolve(target string) string {
	w.f.rec("resolve", target)
	return target
}

func (w linuxFS) Cwd() string {
	w.f.rec("cwd", true)
	return w.f.cwd
}

func (w linuxFS) Home() string {
	w.f.rec("home", true)
	return w.f.home
}

func (w linuxFS) ExpandUser(target string) string {
	if target == "~" {
		return w.f.home
	}
	if strings.HasPrefix(target, "~/") {
		return w.f.home + target[1:]
	}
	return target
}

func (w linuxFS) MkdirAll(target string) error {
	w.f.rec("mkdir", target, true, true)
	pieces := []string{}
	for _, piece := range strings.Split(target, "/") {
		if piece != "" {
			pieces = append(pieces, piece)
		}
	}
	current := ""
	if strings.HasPrefix(target, "/") {
		current = "/"
	}
	for _, piece := range pieces {
		current = strings.TrimRight(current, "/") + "/" + piece
		w.f.putDir(current)
	}
	w.f.putDir(target)
	return nil
}

func (w linuxFS) WriteText(target string, text string, newline string) error {
	converted := text
	switch newline {
	case "\r\n":
		converted = strings.ReplaceAll(text, "\n", "\r\n")
	case "\r":
		converted = strings.ReplaceAll(text, "\n", "\r")
	}
	w.f.rec("write_text", target, converted)
	mode := 0o100644
	if node, ok := w.f.nodes[target]; ok {
		mode = node.mode
	}
	w.f.putFile(target, []byte(converted), mode, 0, nil)
	w.f.nodes[target].text = converted
	return nil
}

func (w linuxFS) WriteBytes(target string, data []byte) error {
	w.f.rec("write_bytes", target, len(data))
	mode := 0o100644
	if node, ok := w.f.nodes[target]; ok {
		mode = node.mode
	}
	w.f.putFile(target, data, mode, 0, nil)
	return nil
}

func (w linuxFS) Chmod(target string, mode int) error {
	w.f.rec("chmod", target, mode)
	node, ok := w.f.nodes[target]
	if !ok {
		return os.ErrNotExist
	}
	node.mode = (node.mode & 0o170000) | (mode & 0o7777)
	return nil
}

func (w linuxFS) RemoveAll(target string) error {
	w.f.rec("rmtree", target)
	w.f.rmtree(target)
	return nil
}

func (w linuxFS) Copy2(src string, dst string) error {
	w.f.rec("copy2", src, dst)
	node, ok := w.f.nodes[src]
	if !ok || node.kind != "file" {
		return os.ErrNotExist
	}
	size := node.size
	w.f.putFile(dst, append([]byte{}, node.data...), node.mode, node.mtime, &size)
	return nil
}

func (w linuxFS) CopyFileObj(src linux.FileHandle, dst linux.FileHandle) (int, error) {
	srcHandle := src.(*fakeHandle)
	dstHandle := dst.(*fakeHandle)
	data := append([]byte{}, srcHandle.data[srcHandle.pos:]...)
	srcHandle.pos += len(data)
	dstHandle.data = append(dstHandle.data, data...)
	w.f.putFile(dstHandle.path, append([]byte{}, dstHandle.data...), dstHandle.mode, 0, nil)
	w.f.rec("copyfileobj", srcHandle.path, dstHandle.path, len(data))
	return len(data), nil
}

// ── linux.ShutilOps / packaging.BuildFS 复用同一份 ──────────────────────────

type linuxShutil struct{ f *pkgFake }

func (s linuxShutil) Which(name string) string {
	s.f.rec("which", name)
	return s.f.which[name]
}

func (s linuxShutil) Copy2(src string, dst string) error { return linuxFS{s.f}.Copy2(src, dst) }

func (s linuxShutil) Rmtree(target string, ignoreErrors bool) error {
	s.f.rec("rmtree", target)
	s.f.rmtree(target)
	return nil
}

func (f *pkgFake) rmtree(target string) {
	trimmed := strings.TrimRight(target, "/")
	prefix := trimmed + "/"
	for key := range f.nodes {
		if key == trimmed || strings.HasPrefix(key, prefix) {
			delete(f.nodes, key)
		}
	}
	kept := f.order[:0]
	for _, item := range f.order {
		if item == trimmed || strings.HasPrefix(item, prefix) {
			continue
		}
		kept = append(kept, item)
	}
	f.order = kept
}

// ── 句柄 ────────────────────────────────────────────────────────────────────

type fakeHandle struct {
	f    *pkgFake
	path string
	data []byte
	pos  int
	mode int
}

func (h *fakeHandle) Path() string { return h.path }

func (h *fakeHandle) Read(size int) ([]byte, error) {
	end := len(h.data)
	if size >= 0 && h.pos+size < end {
		end = h.pos + size
	}
	chunk := append([]byte{}, h.data[h.pos:end]...)
	h.pos += len(chunk)
	h.f.rec("read", h.path, len(chunk))
	return chunk, nil
}

func (h *fakeHandle) Write(data []byte) (int, error) {
	h.f.rec("write", h.path, len(data))
	h.data = append(h.data, data...)
	h.f.putFile(h.path, append([]byte{}, h.data...), h.mode, 0, nil)
	return len(data), nil
}

func (h *fakeHandle) Close() error { return nil }

// ── packaging.BuildFS ───────────────────────────────────────────────────────

type packFS struct{ f *pkgFake }

func (w packFS) IsFile(target string) bool { return linuxFS{w.f}.IsFile(target) }
func (w packFS) IsDir(target string) bool  { return linuxFS{w.f}.IsDir(target) }
func (w packFS) Exists(target string) bool { return linuxFS{w.f}.Exists(target) }
func (w packFS) Stat(target string) (packaging.FileStat, error) {
	stat, err := linuxFS{w.f}.Stat(target)
	return packaging.FileStat{Size: stat.Size, Mode: stat.Mode, Mtime: stat.Mtime}, err
}
func (w packFS) ReadText(target string) (string, error)  { return linuxFS{w.f}.ReadText(target) }
func (w packFS) ReadBytes(target string) ([]byte, error) { return linuxFS{w.f}.ReadBytes(target) }
func (w packFS) Rglob(root string, pattern string) []string {
	return linuxFS{w.f}.Rglob(root, pattern)
}
func (w packFS) Glob(base string, pattern string) []string { return linuxFS{w.f}.Glob(base, pattern) }
func (w packFS) Resolve(target string) string              { return linuxFS{w.f}.Resolve(target) }
func (w packFS) MkdirAll(target string) error              { return linuxFS{w.f}.MkdirAll(target) }
func (w packFS) WriteText(target string, text string, newline string) error {
	return linuxFS{w.f}.WriteText(target, text, newline)
}
func (w packFS) WriteBytes(target string, data []byte) error {
	return linuxFS{w.f}.WriteBytes(target, data)
}
func (w packFS) Chmod(target string, mode int) error { return linuxFS{w.f}.Chmod(target, mode) }
func (w packFS) RemoveAll(target string) error       { return linuxFS{w.f}.RemoveAll(target) }
func (w packFS) Copy2(src string, dst string) error  { return linuxFS{w.f}.Copy2(src, dst) }

// ── packaging.ZipOps / packaging.Clock / PlatformFacts ──────────────────────

type packZip struct{ f *pkgFake }

func (z packZip) Create(target string, compression int) (packaging.ZipWriter, error) {
	z.f.rec("zip", target, "w", compression)
	entries := &[]any{}
	z.f.zips[target] = entries
	return &fakeZipWriter{f: z.f, entries: entries}, nil
}

type fakeZipWriter struct {
	f       *pkgFake
	entries *[]any
}

func (w *fakeZipWriter) Write(info packaging.ZipInfo, data []byte) error {
	date := []any{info.DateTime[0], info.DateTime[1], info.DateTime[2],
		info.DateTime[3], info.DateTime[4], info.DateTime[5]}
	w.f.rec("zip_writestr", info.Name, date, int(info.ExternalAttr),
		info.CompressType, len(data))
	*w.entries = append(*w.entries, pyjson.NewObjectFrom(
		pyjson.F("name", info.Name),
		pyjson.F("size", len(data)),
		pyjson.F("external_attr", int(info.ExternalAttr)),
		pyjson.F("compress_type", info.CompressType)))
	return nil
}

func (w *fakeZipWriter) Close() error { return nil }

type packClock struct{ f *pkgFake }

func (c packClock) Now() float64 { return c.f.now }

func (c packClock) Gmtime(seconds float64) packaging.TimeParts {
	c.f.rec("gmtime", seconds)
	return partsAt(seconds)
}

// Localtime **钉成 UTC**（与 regen 的假时钟同口径）：zip 条目契约是 `date_time` 的
// 六元组形状，不是构建机的时区。
func (c packClock) Localtime(seconds float64) packaging.TimeParts {
	c.f.rec("localtime", seconds)
	return partsAt(seconds)
}

func (c packClock) Strftime(format string, parts packaging.TimeParts) string {
	out := strftime(format, parts)
	c.f.rec("strftime", format, out)
	return out
}

func partsAt(seconds float64) packaging.TimeParts {
	value := time.Unix(int64(seconds), 0).UTC()
	return packaging.TimeParts{Year: value.Year(), Month: int(value.Month()),
		Day: value.Day(), Hour: value.Hour(), Min: value.Minute(), Sec: value.Second()}
}

func strftime(format string, parts packaging.TimeParts) string {
	out := format
	for _, pair := range []struct {
		token string
		value string
	}{
		{"%Y", padLeft(strconv.Itoa(parts.Year), 4)},
		{"%m", padLeft(strconv.Itoa(parts.Month), 2)},
		{"%d", padLeft(strconv.Itoa(parts.Day), 2)},
		{"%H", padLeft(strconv.Itoa(parts.Hour), 2)},
		{"%M", padLeft(strconv.Itoa(parts.Min), 2)},
		{"%S", padLeft(strconv.Itoa(parts.Sec), 2)},
	} {
		out = strings.ReplaceAll(out, pair.token, pair.value)
	}
	return out
}

func padLeft(text string, width int) string {
	for len(text) < width {
		text = "0" + text
	}
	return text
}

type platformFacts struct{ f *pkgFake }

func (p platformFacts) Machine() string {
	p.f.rec("machine", p.f.machine)
	return p.f.machine
}

func (p platformFacts) System() string {
	p.f.rec("system", p.f.system)
	return p.f.system
}

// ── 假件装配 ────────────────────────────────────────────────────────────────

func (f *pkgFake) linuxDeps() linux.Deps {
	return linux.Deps{
		FS:       linuxFS{f},
		Shutil:   linuxShutil{f},
		Run:      f.run,
		TempDir:  func(prefix string) string { f.rec("mkdtemp", prefix); return f.tempdir },
		Platform: platformFacts{f},
		Environ:  f.environ,
		HTTPGet:  f.httpGet,
		GateEnv:  func(string) string { return "1" },
	}
}

func (f *pkgFake) buildDeps() packaging.BuildDeps {
	return packaging.BuildDeps{
		FS:         packFS{f},
		Zip:        packZip{f},
		Run:        f.packRun,
		Environ:    f.environ,
		Which:      func(name string) string { f.rec("which", name); return f.which[name] },
		Clock:      packClock{f},
		Executable: func() string { return f.executab },
		Version:    func() string { return "" },
		GateEnv:    func(string) string { return "1" },
	}
}

func (f *pkgFake) environ(name string) (string, bool) {
	f.rec("environ", name)
	value, ok := f.env[name]
	return value, ok
}

func (f *pkgFake) httpGet(url string, timeout float64) ([]byte, error) {
	f.rec("http_get", url, timeout)
	return f.payload(url)
}

func (f *pkgFake) fetcher(url string, timeout float64) ([]byte, error) {
	f.rec("fetch", url, timeout)
	return f.payload(url)
}

func (f *pkgFake) payload(url string) ([]byte, error) {
	if f.fetchFail[url] {
		return nil, errConnectionReset
	}
	text, ok := f.fetch[url]
	if !ok {
		return nil, errConnectionReset
	}
	return hex.DecodeString(text)
}

type connectionReset struct{}

func (connectionReset) Error() string { return "connection reset" }

var errConnectionReset = connectionReset{}

func (f *pkgFake) run(argv []string, opts linux.RunOptions) (*linux.RunResult, error) {
	code, stdout, stderr, err := f.runCommon(argv, opts.TimeoutSeconds, opts.Env)
	if err != nil {
		return nil, err
	}
	return &linux.RunResult{Code: code, Stdout: stdout, Stderr: stderr}, nil
}

func (f *pkgFake) packRun(argv []string, opts packaging.RunOptions) (*packaging.RunResult, error) {
	code, stdout, stderr, err := f.runCommon(argv, opts.TimeoutSeconds, opts.Env)
	if err != nil {
		return nil, err
	}
	return &packaging.RunResult{Code: code, Stdout: stdout, Stderr: stderr}, nil
}

func (f *pkgFake) runCommon(argv []string, timeout *int, env map[string]string) (int, string, string, error) {
	argvAny := make([]any, 0, len(argv))
	for _, item := range argv {
		argvAny = append(argvAny, item)
	}
	var timeoutAny any
	if timeout != nil {
		timeoutAny = *timeout
	}
	var envAny any
	if env != nil {
		table := map[string]any{}
		for key, value := range env {
			table[key] = value
		}
		envAny = table
	}
	f.rec("run", argvAny, timeoutAny, nil, envAny)
	key := strings.Join(argv, " ")
	if f.runFail[key] {
		return 0, "", "", os.ErrNotExist
	}
	spec := f.runs[key]
	if spec == nil {
		return 0, "", "", nil
	}
	for _, item := range golden.Arr(spec, "creates") {
		row, _ := item.([]any)
		if len(row) < 2 {
			continue
		}
		target, _ := row[0].(string)
		size := anyToInt(row[1])
		mode := 0o100644
		if len(row) > 3 {
			mode = anyToInt(row[3])
		}
		data := []byte{}
		if len(row) > 2 {
			if text, ok := row[2].(string); ok && text != "" {
				if decoded, err := hex.DecodeString(text); err == nil {
					data = decoded
				}
			}
		}
		f.putFile(target, data, mode, 0, &size)
	}
	return int(golden.Int(spec, "rc")), golden.Str(spec, "stdout"), golden.Str(spec, "stderr"), nil
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）──────────────

func runLinuxPackageCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	fake := newPkgFake(c)
	deps := fake.linuxDeps()
	build := fake.buildDeps()

	ok := func(result any) *pyjson.Object { return caseResult(result, fake) }
	exc := func(err error) *pyjson.Object {
		if err == nil {
			t.Fatalf("用例 %s 期望报错，但 Go 没有报错", golden.Str(c, "id"))
		}
		return caseResult(pyjson.NewObjectFrom(pyjson.F("error", "<EXC>")), fake)
	}

	switch fn := golden.Str(c, "fn"); fn {

	case "deb_arch":
		return ok(pyjson.NewObjectFrom(pyjson.F("arch", deps.DebArch(golden.Str(c, "machine_arg")))))

	case "deb_version":
		return ok(pyjson.NewObjectFrom(pyjson.F("version", deps.DebVersion(golden.Str(c, "version")))))

	case "control_text":
		arch := golden.Str(c, "arch")
		if arch == "" {
			arch = "amd64"
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("text", deps.ControlText(linux.Controller{
			Version:     golden.Str(c, "version"),
			Arch:        arch,
			InstalledKB: int(golden.Int(c, "installed_kb")),
			Maintainer:  golden.Str(c, "maintainer"),
			Description: golden.Str(c, "description"),
		}))))

	case "launcher_text":
		return ok(pyjson.NewObjectFrom(pyjson.F("text", linux.LauncherText())))

	case "desktop_text":
		return ok(pyjson.NewObjectFrom(pyjson.F("text", linux.DesktopText(golden.Str(c, "version")))))

	case "readme_text":
		version := golden.Str(c, "version")
		if version == "" {
			version = "0.0.0"
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("text", linux.ReadmeText(version))))

	case "staging_tree":
		var installed *int
		if golden.Has(c, "installed_kb") && golden.Value(c, "installed_kb") != nil {
			value := int(golden.Int(c, "installed_kb"))
			installed = &value
		}
		arch := golden.Str(c, "arch")
		if arch == "" {
			arch = "amd64"
		}
		tree, err := deps.StagingTree(golden.Str(c, "artifact"), linux.StagingOptions{
			Version: golden.Str(c, "version"), Arch: arch,
			InstalledKB: installed, Maintainer: golden.Str(c, "maintainer")})
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("entries", treeRows(tree))))

	case "populate":
		tree := linux.Tree{}
		for _, raw := range golden.Arr(c, "tree") {
			row := golden.Obj(raw)
			tree = append(tree, linux.TreeEntry{
				Target: golden.Str(row, "target"),
				Source: golden.Str(row, "source"),
				Text:   golden.Str(row, "text"),
			})
		}
		count, err := deps.Populate(golden.Str(c, "staging"), tree)
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("files", count)))

	case "artifact_version":
		timeout := int(golden.Int(c, "timeout"))
		if timeout == 0 {
			timeout = 120
		}
		version, err := deps.ArtifactVersion(golden.Str(c, "artifact"), timeout)
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("version", version)))

	case "sane_permissions":
		if err := deps.AssertSanePermissions(golden.Str(c, "control_dir")); err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("ok", true)))

	case "build_deb":
		result, err := deps.BuildDeb(golden.Str(c, "artifact"), linux.DebOptions{
			OutDir:     golden.Str(c, "out_dir"),
			Version:    golden.Str(c, "version"),
			Maintainer: golden.Str(c, "maintainer"),
			WorkDir:    optionalString(c, "work_dir"),
		})
		if err != nil {
			return exc(err)
		}
		object := result.ToDict(deps)
		object.Set("steps", stringsToAny(result.Steps))
		return ok(object)

	case "inspect_deb":
		object, err := deps.InspectDeb(golden.Str(c, "deb"))
		if err != nil {
			return exc(err)
		}
		return ok(object)

	case "appimage_arch":
		arch, err := deps.AppImageArch(golden.Str(c, "machine_arg"))
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("arch", arch)))

	case "runtime_url":
		arch := golden.Str(c, "arch")
		if arch == "" {
			arch = "x86_64"
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("url", linux.RuntimeURL(arch))))

	case "runtime_cache_dir":
		return ok(pyjson.NewObjectFrom(pyjson.F("dir", deps.RuntimeCacheDir())))

	case "fetch_runtime":
		var fetcher linux.Fetcher
		if !golden.Bool(c, "use_default_http") {
			fetcher = fake.fetcher
		}
		path, err := deps.FetchRuntime(linux.FetchOptions{
			Arch:           golden.Str(c, "arch"),
			CacheDir:       optionalString(c, "cache_dir"),
			ExpectedSha256: golden.Str(c, "expected_sha256"),
			Fetcher:        fetcher,
			TimeoutSeconds: caseFloat(c, "timeout", 180),
			Attempts:       int(golden.Int(c, "attempts")),
		})
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("path", path)))

	case "apprun_text":
		return ok(pyjson.NewObjectFrom(pyjson.F("text", linux.AppRunText())))

	case "appimage_desktop_text":
		return ok(pyjson.NewObjectFrom(
			pyjson.F("text", linux.AppImageDesktopText(golden.Str(c, "version")))))

	case "appdir_tree":
		tree, err := deps.AppDirTree(golden.Str(c, "artifact"), golden.Str(c, "version"),
			golden.Str(c, "icon"))
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("entries", treeRows(tree))))

	case "normalize_modes":
		changed, err := deps.NormalizeModes(golden.Str(c, "appdir"))
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("changed", changed)))

	case "build_appimage":
		result, err := deps.BuildAppImage(golden.Str(c, "artifact"), linux.AppImageOptions{
			OutDir:               golden.Str(c, "out_dir"),
			Version:              golden.Str(c, "version"),
			Icon:                 golden.Str(c, "icon"),
			Runtime:              golden.Str(c, "runtime"),
			WorkDir:              optionalString(c, "work_dir"),
			AllowUnpinnedRuntime: golden.Bool(c, "allow_unpinned"),
		})
		if err != nil {
			return exc(err)
		}
		object := result.ToDict(deps)
		object.Set("steps", stringsToAny(result.Steps))
		return ok(object)

	case "appimage_offset":
		offset, err := deps.AppImageOffset(golden.Str(c, "image"))
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("offset", offset)))

	case "inspect_appimage":
		object, err := deps.InspectAppImage(golden.Str(c, "image"))
		if err != nil {
			return exc(err)
		}
		return ok(object)

	case "pack_runtime_closure":
		root := golden.Str(c, "root")
		if root == "" {
			root = "deployfix"
		}
		names, err := build.RuntimeClosure(golden.Str(c, "lock"), root)
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("names", stringsToAny(names))))

	case "pack_package_versions":
		versions, err := build.PackageVersions(golden.Str(c, "lock"), golden.StrList(c, "names"))
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(pyjson.F("versions", versions)))

	case "pack_collect_files":
		files, missing, err := build.CollectFiles(golden.Str(c, "site_packages"),
			golden.StrList(c, "names"))
		if err != nil {
			return exc(err)
		}
		table := map[string]any{}
		for key, value := range files {
			table[key] = value
		}
		return ok(pyjson.NewObjectFrom(
			pyjson.F("files", table),
			pyjson.F("missing", stringsToAny(missing))))

	case "pack_tree_stats":
		count, size, digest, err := build.TreeStats(golden.Str(c, "root"))
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(
			pyjson.F("count", count),
			pyjson.F("size", size),
			pyjson.F("sha256", digest)))

	case "pack_manifest_dict":
		packages := map[string]string{}
		if table := golden.Obj(golden.Value(c, "packages")); table != nil {
			for _, field := range table.Fields() {
				packages[field.Key], _ = field.Value.(string)
			}
		}
		entrypoints := map[string]string{}
		if table := golden.Obj(golden.Value(c, "entrypoints")); table != nil {
			for _, field := range table.Fields() {
				entrypoints[field.Key], _ = field.Value.(string)
			}
		}
		manifest := packaging.BundleManifest{
			Version:        golden.Str(c, "version"),
			CreatedAt:      golden.Str(c, "created_at"),
			PythonRequires: golden.Str(c, "python_requires"),
			Packages:       packages,
			FileCount:      int(golden.Int(c, "file_count")),
			SizeBytes:      golden.Int(c, "size_bytes"),
			TreeSHA256:     golden.Str(c, "tree_sha256"),
			Entrypoints:    entrypoints,
			Verified:       golden.Bool(c, "verified"),
		}
		payload := manifest.ToDict()
		order := []any{}
		for _, field := range payload.Fields() {
			order = append(order, field.Key)
		}
		packagesOrder := []any{}
		if table := golden.Obj(golden.Value(payload, "packages")); table != nil {
			for _, field := range table.Fields() {
				packagesOrder = append(packagesOrder, field.Key)
			}
		}
		return ok(pyjson.NewObjectFrom(
			pyjson.F("dict", payload),
			pyjson.F("order", order),
			pyjson.F("packages_order", packagesOrder)))

	case "pack_verify_bundle":
		timeout := int(golden.Int(c, "timeout"))
		if timeout == 0 {
			timeout = 120
		}
		verified, output, err := build.VerifyBundle(golden.Str(c, "out"),
			golden.Str(c, "python_exe"), timeout)
		if err != nil {
			return exc(err)
		}
		return ok(pyjson.NewObjectFrom(
			pyjson.F("ok", verified), pyjson.F("output", output)))

	case "pack_zip_bundle":
		target, err := build.ZipBundle(golden.Str(c, "out"), golden.Str(c, "zip_path"))
		if err != nil {
			return exc(err)
		}
		entries := []any{}
		if stored, ok := fake.zips[target]; ok && stored != nil {
			entries = *stored
		}
		return ok(pyjson.NewObjectFrom(
			pyjson.F("target", target), pyjson.F("entries", entries)))

	case "constants":
		// 常量表不碰机器 → `calls` 必须为空表（与 regen 侧 `_c_constants` 对齐）。
		return ok(constantsLinuxPackage())

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

func caseResult(result any, fake *pkgFake) *pyjson.Object {
	calls := []any{}
	for _, item := range fake.calls {
		calls = append(calls, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("result", result),
		pyjson.F("calls", calls))
}

func newPkgFake(c *pyjson.Object) *pkgFake {
	fake := &pkgFake{
		which:     map[string]string{},
		runs:      map[string]*pyjson.Object{},
		runFail:   map[string]bool{},
		fetch:     map[string]string{},
		fetchFail: map[string]bool{},
		zips:      map[string]*[]any{},
		executab:  "/usr/bin/python3",
		machine:   "x86_64",
		system:    "Linux",
		env:       map[string]string{},
		now:       1600000000.0,
		tempdir:   "/tmp/deployfix-work",
	}
	fake.loadFS(golden.Obj(golden.Value(c, "fs")))
	if table := golden.Obj(golden.Value(c, "which")); table != nil {
		for _, field := range table.Fields() {
			fake.which[field.Key] = golden.Str(table, field.Key)
		}
	}
	if table := golden.Obj(golden.Value(c, "runs")); table != nil {
		for _, field := range table.Fields() {
			fake.runs[field.Key] = golden.Obj(field.Value)
		}
	}
	for _, item := range golden.StrList(c, "run_fail") {
		fake.runFail[item] = true
	}
	if table := golden.Obj(golden.Value(c, "fetch")); table != nil {
		for _, field := range table.Fields() {
			fake.fetch[field.Key] = golden.Str(table, field.Key)
		}
	}
	for _, item := range golden.StrList(c, "fetch_fail") {
		fake.fetchFail[item] = true
	}
	if value := golden.Str(c, "tempdir"); value != "" {
		fake.tempdir = value
	}
	if golden.Has(c, "now") {
		fake.now = caseFloat(c, "now", fake.now)
	}
	if value := golden.Str(c, "machine"); value != "" {
		fake.machine = value
	}
	if value := golden.Str(c, "system"); value != "" {
		fake.system = value
	}
	if value := golden.Str(c, "executable"); value != "" {
		fake.executab = value
	}
	if table := golden.Obj(golden.Value(c, "env")); table != nil {
		for _, field := range table.Fields() {
			fake.env[field.Key] = golden.Str(table, field.Key)
		}
	}
	return fake
}

func optionalString(c *pyjson.Object, key string) *string {
	if !golden.Has(c, key) || golden.Value(c, key) == nil {
		return nil
	}
	value := golden.Str(c, key)
	return &value
}

func treeRows(tree linux.Tree) []any {
	out := []any{}
	for _, entry := range tree {
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("target", entry.Target),
			pyjson.F("source", entry.Source),
			pyjson.F("text", entry.Text)))
	}
	return out
}

func stringsToAny(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// constantsLinuxPackage 走**生产的那两份**常量表（测试不许自己造一张表 ——
// 那样测的是"测试自己的表"，生产改错了也照样绿）。
func constantsLinuxPackage() *pyjson.Object {
	merged := pyjson.NewObject()
	for _, field := range linux.Constants().Fields() {
		merged.Set(field.Key, field.Value)
	}
	for _, field := range packaging.BuildConstants().Fields() {
		merged.Set(field.Key, field.Value)
	}
	return merged
}

// ── 小工具（避免把 regexp/sort 混进假件的方法里）────────────────────────────

func sortStrings(items []string) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j] < items[j-1]; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

// anyToInt 把 JSON 解出来的数字（`json.Number`）折成 int。
func anyToInt(value any) int {
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
		if parsed, err := typed.Float64(); err == nil {
			return int(parsed)
		}
	case float64:
		return int(typed)
	case int64:
		return int(typed)
	case int:
		return typed
	case string:
		if parsed, err := strconv.Atoi(typed); err == nil {
			return parsed
		}
	}
	return 0
}
