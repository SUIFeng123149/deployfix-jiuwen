package toolchain_test

import (
	"errors"
	"os"
	"sort"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
)

// 工具链模块**安装面**的金标（P2 第十三块）：`extract` / `install` / `shim` / `shim_write` /
// `project_version` / `plans` / `env` / `listing`。
//
// 与 `testdata/golden/toolchain/regen.py` **同形**（每条 `{"result": …, "calls": […]}`），
// 而这一半的注入面比探侧面宽得多 —— 因为参考实现这一半会**出网、解包、写盘**：
//
//	Downloader  ← `install(fetcher=…)` 的真入参（下载的 URL / 落到哪个路径 / 超时全进 calls）
//	FetchText   ← `urllib.request.urlopen`（`<url>.sha512` 侧车）
//	Extractor   ← `tarfile.open` / `zipfile.ZipFile`（**假件也必须走 `SafePlan`**，
//	              于是"非法路径 / strip 剥几层"在 install 链路上也是真的在跑）
//	WriteFS     ← `Path.mkdir/write_text/chmod/stat/unlink/rename/glob/iterdir` + `shutil.rmtree/copyfile`
//	ReadBytes   ← `Path.open("rb")`（`_sha512`）
//	ReadText    ← `Path.read_text`（项目文件里的版本声明）
//	HostOS/CRLF ← `winhost.host_os` / `winhost.enable_crlf_safe_scripts`
//	Environ     ← `os.environ.get`（`toolchain_env` 读 PATH，§10.4 第 67 条）
//	PathSep     ← `os.pathsep`（平台常量，同样注入）
//
// 闸门：金标冻的是**闸门开着**时的行为（= 参考实现的行为）。生产默认关着，那条路由
// `install_test.go` 的落痕哨兵 + 真机验收钉住。

// ── 假文件系统（**可变**：install 会 mkdir / rename / rmtree，后续问法必须看得见）──────

type fakeTree struct {
	kind    map[string]string // path → "file" | "dir"
	order   []string
	content map[string]string
	extra   map[string]bool // `fs.exists`："存在但不知道是文件还是目录"
	modes   map[string]int
	calls   *[]any
}

func newFakeTree(c *pyjson.Object, calls *[]any) *fakeTree {
	tree := &fakeTree{
		kind:    map[string]string{},
		content: map[string]string{},
		extra:   map[string]bool{},
		modes:   map[string]int{},
		calls:   calls,
	}
	spec := golden.Obj(golden.Value(c, "fs"))
	if spec == nil {
		return tree
	}
	for _, raw := range golden.Arr(spec, "dirs") {
		if text, ok := raw.(string); ok {
			tree.put(text, "dir")
		}
	}
	for _, raw := range golden.Arr(spec, "files") {
		if text, ok := raw.(string); ok {
			tree.put(text, "file")
		}
	}
	if read := golden.Obj(golden.Value(spec, "read")); read != nil {
		for _, field := range read.Fields() {
			if text, ok := field.Value.(string); ok {
				tree.content[field.Key] = text
				tree.put(field.Key, "file")
			}
		}
	}
	for _, raw := range golden.Arr(spec, "exists") {
		if text, ok := raw.(string); ok {
			tree.extra[text] = true
		}
	}
	if modes := golden.Obj(golden.Value(spec, "modes")); modes != nil {
		for _, field := range modes.Fields() {
			if number, ok := field.Value.(interface{ Int64() (int64, error) }); ok {
				if value, err := number.Int64(); err == nil {
					tree.modes[field.Key] = int(value)
				}
			}
		}
	}
	return tree
}

// ── 静默的树操作（**不进 calls**）──
//
// 为什么需要：参考实现里"写进假文件系统"这件事发生在**假 tar/zip 的 extract 里**，
// 它只记 `tar_extract`，不记 `write`。Go 的假解包器必须照做，否则 calls 对不上。

func (f *fakeTree) put(path, kind string) {
	if _, ok := f.kind[path]; !ok {
		f.order = append(f.order, path)
	}
	f.kind[path] = kind
}

func (f *fakeTree) children(path string) []string {
	prefix := strings.TrimRight(path, "/") + "/"
	out := []string{}
	for _, item := range f.order {
		if strings.HasPrefix(item, prefix) && !strings.Contains(item[len(prefix):], "/") {
			out = append(out, item)
		}
	}
	return out
}

func (f *fakeTree) subtree(path string) []string {
	prefix := strings.TrimRight(path, "/") + "/"
	out := []string{}
	for _, item := range f.order {
		if item == path || strings.HasPrefix(item, prefix) {
			out = append(out, item)
		}
	}
	return out
}

func (f *fakeTree) forget(path string) {
	for _, item := range f.subtree(path) {
		f.order = removeString(f.order, item)
		delete(f.kind, item)
		delete(f.content, item)
	}
}

func (f *fakeTree) rename(source, target string) {
	for _, item := range f.subtree(source) {
		moved := target + item[len(source):]
		kind := f.kind[item]
		delete(f.kind, item)
		if _, ok := f.kind[moved]; !ok {
			f.order = append(f.order, moved)
		}
		f.kind[moved] = kind
		if text, ok := f.content[item]; ok {
			f.content[moved] = text
			delete(f.content, item)
		}
		f.order = removeString(f.order, item)
	}
}

// mkdirRecursive 复刻 `mkdir(parents=True, exist_ok=True)` 的最终形态（静默）。
func (f *fakeTree) mkdirRecursive(path string) {
	for _, part := range prefixes(path) {
		f.put(part, "dir")
	}
	f.put(path, "dir")
}

func (f *fakeTree) silentExists(path string) bool {
	return f.kind[path] != "" || f.extra[path]
}

// ── 会记录的树操作（= `toolchain.FS` + `toolchain.WriteFS` + 读面）──

func (f *fakeTree) IsFile(path string) bool {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("file", path)))
	return f.kind[path] == "file"
}

func (f *fakeTree) Exists(path string) bool {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("exists", path)))
	return f.silentExists(path)
}

func (f *fakeTree) IsDir(path string) bool {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("is_dir", path)))
	return f.kind[path] == "dir"
}

func (f *fakeTree) ListDir(path string) []string {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("iterdir", path)))
	return f.children(path)
}

func (f *fakeTree) Glob(dir, pattern string) []string {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("glob", []any{dir, pattern})))
	full := strings.TrimRight(dir, "/") + "/" + pattern
	out := []string{}
	for _, item := range f.order {
		if matchGlob(item, full) {
			out = append(out, item)
		}
	}
	sort.Strings(out)
	return out
}

func (f *fakeTree) MkdirAll(path string) error {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("mkdir", path)))
	f.mkdirRecursive(path)
	return nil
}

func (f *fakeTree) WriteFile(path string, data []byte, _ os.FileMode) error {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("write", []any{path, string(data)})))
	f.put(path, "file")
	f.content[path] = string(data)
	return nil
}

func (f *fakeTree) RemoveAll(path string) error {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("rmtree", path)))
	f.forget(path)
	return nil
}

func (f *fakeTree) Remove(path string) error {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("unlink", path)))
	f.forget(path)
	return nil
}

func (f *fakeTree) Rename(source, target string) error {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("rename", []any{source, target})))
	f.rename(source, target)
	return nil
}

func (f *fakeTree) CopyFile(source, target string) error {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("copyfile", []any{source, target})))
	f.put(target, "file")
	f.content[target] = f.content[source]
	return nil
}

func (f *fakeTree) readBytes(path string) ([]byte, error) {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("open", []any{path, "rb"})))
	if text, ok := f.content[path]; ok {
		return []byte(text), nil
	}
	return nil, errors.New("No such file or directory: '" + path + "'")
}

func (f *fakeTree) readText(path string) (string, error) {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("read", path)))
	if text, ok := f.content[path]; ok {
		return text, nil
	}
	return "", errors.New("No such file or directory: '" + path + "'")
}

func (f *fakeTree) chmod(path string, mode os.FileMode) error {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("chmod", []any{path, int(mode)})))
	f.modes[path] = int(mode)
	return nil
}

func (f *fakeTree) statMode(path string) (os.FileMode, bool) {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F("stat", path)))
	if !f.silentExists(path) {
		return 0, false
	}
	return os.FileMode(f.modes[path]), true
}

// ── 假下载器 / 侧车 / 解包器 ─────────────────────────────────────────────────

func downloaderFor(c *pyjson.Object, tree *fakeTree, calls *[]any) toolchain.Downloader {
	table := map[string]*pyjson.Object{}
	for _, raw := range golden.Arr(c, "downloads") {
		item := golden.Obj(raw)
		if item != nil {
			table[golden.Str(item, "url")] = item
		}
	}
	fallback := golden.Obj(golden.Value(c, "download_default"))
	return func(url, dest string, timeout int) error {
		record(calls, pyjson.NewObjectFrom(
			pyjson.F("fetch", []any{url, dest, timeout})))
		item := table[url]
		if item == nil {
			item = fallback
		}
		if item == nil {
			item = pyjson.NewObjectFrom(pyjson.F("raise", "OSError: no such source"))
		}
		if message := golden.Str(item, "raise"); message != "" {
			return raiseFrom(message)
		}
		tree.put(dest, "file")
		tree.content[dest] = string(blobOf(item, "body", "body_b"))
		return nil
	}
}

func fetchTextFor(c *pyjson.Object, calls *[]any) toolchain.FetchText {
	table := map[string]*pyjson.Object{}
	for _, raw := range golden.Arr(c, "urlopens") {
		item := golden.Obj(raw)
		if item != nil {
			table[golden.Str(item, "url")] = item
		}
	}
	return func(url string, timeout int) (string, error) {
		record(calls, pyjson.NewObjectFrom(pyjson.F("urlopen", []any{url, timeout})))
		item := table[url]
		if item == nil || golden.Str(item, "raise") != "" {
			return "", errors.New("no checksum sidecar")
		}
		return golden.Str(item, "text"), nil
	}
}

// fakeExtractor 复刻 regen 的假 `tarfile.open` / `zipfile.ZipFile`：
// 只给"归档里有哪些条目"，**裁决仍然走真 `SafePlan`**，落盘写进假树（且只记 `*_extract`）。
type fakeExtractor struct {
	c     *pyjson.Object
	tree  *fakeTree
	calls *[]any
}

func (f fakeExtractor) ExtractTar(archive, dest string, strip int) error {
	return f.extract("tar", archive, dest, strip)
}

func (f fakeExtractor) ExtractZip(archive, dest string, strip int) error {
	return f.extract("zip", archive, dest, strip)
}

func (f fakeExtractor) extract(kind, archive, dest string, strip int) error {
	record(f.calls, pyjson.NewObjectFrom(pyjson.F(kind+"_open", archive)))
	members := golden.Obj(golden.Value(f.c, "archive_members"))
	entries := []toolchain.ArchiveEntry{}
	for _, raw := range golden.Arr(members, kind) {
		name, _ := raw.(string)
		entries = append(entries, toolchain.ArchiveEntry{
			Name: name, Data: []byte("x"), Dir: strings.HasSuffix(name, "/")})
	}
	plan, err := toolchain.SafePlan(entries, strip)
	if err != nil {
		return err
	}
	for _, entry := range plan {
		record(f.calls, pyjson.NewObjectFrom(
			pyjson.F(kind+"_extract", []any{entry.Name, dest})))
		target := toolchain.PosixJoin(dest, entry.Name)
		// 与 regen 的假 `extract` 一样：**只把这一条记进树**（不补父目录、不记 write）。
		if entry.Dir || strings.HasSuffix(entry.Name, "/") {
			f.tree.put(strings.TrimRight(target, "/"), "dir")
			continue
		}
		f.tree.put(target, "file")
		f.tree.content[target] = string(entry.Data)
	}
	return nil
}

// ── 完整的 deps（19 个注入点）───────────────────────────────────────────────

func depsWithTree(t *testing.T, c *pyjson.Object, calls *[]any, tree *fakeTree) toolchain.Deps {
	t.Helper()
	return depsForBase(t, c, calls, tree)
}

// installFaceDeps 造一套"安装面"的 deps（与 `depsFor` 同一份实现，只是显式拿到树）。
func installFaceDeps(t *testing.T, c *pyjson.Object, calls *[]any) (toolchain.Deps, *fakeTree) {
	t.Helper()
	tree := newFakeTree(c, calls)
	return depsWithTree(t, c, calls, tree), tree
}

// ── 逐组的金标测试 ───────────────────────────────────────────────────────────

func TestGoldenToolchainInstallFace(t *testing.T) {
	cases, expected, err := golden.Load("toolchain")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("extract", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "extract"))
		for _, raw := range golden.Arr(cases, "extract_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, extractCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("archive_name", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "archive_name"))
		for _, raw := range golden.Arr(cases, "archive_name_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			support := &caseSupport{calls: &[]any{}}
			compareJSON(t, id, support.result(toolchain.ArchName(golden.Str(c, "url")), nil),
				golden.Value(want, id))
		}
	})

	t.Run("sha512", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "sha512"))
		for _, raw := range golden.Arr(cases, "sha512_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			support := newCaseSupport(t, c)
			value, err := toolchain.SHA512(support.deps, golden.Str(c, "path"))
			compareJSON(t, id, support.result(value, err), golden.Value(want, id))
		}
	})

	t.Run("install", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "install"))
		for _, raw := range golden.Arr(cases, "install_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, installCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("shim", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "shim"))
		for _, raw := range golden.Arr(cases, "shim_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, shimCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("shim_write", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "shim_write"))
		for _, raw := range golden.Arr(cases, "shim_write_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, shimWriteCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("project_version", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "project_version"))
		for _, raw := range golden.Arr(cases, "project_version_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, projectVersionCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("plans", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "plans"))
		for _, raw := range golden.Arr(cases, "plans_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, plansCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("env", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "env"))
		for _, raw := range golden.Arr(cases, "env_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, envCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("listing", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "listing"))
		for _, raw := range golden.Arr(cases, "listing_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			compareJSON(t, id, listingCase(t, c), golden.Value(want, id))
		}
	})

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		compareJSON(t, "INSTALL_TIMEOUT_S", toolchain.InstallTimeoutS,
			golden.Value(want, "INSTALL_TIMEOUT_S"))
		compareJSON(t, "CHECKSUM_TIMEOUT_S", toolchain.ChecksumTimeoutS,
			golden.Value(want, "CHECKSUM_TIMEOUT_S"))
		compareJSON(t, "WRAPPER_FILES_WINDOWS",
			stringMapToAny(toolchain.WrapperFilesWindows),
			golden.Value(want, "WRAPPER_FILES_WINDOWS"))
		compareJSON(t, "JAVA_NORMALIZE", stringMapToAny(toolchain.JavaNormalize),
			golden.Value(want, "JAVA_NORMALIZE"))
	})
}

// ── 逐条用例 ─────────────────────────────────────────────────────────────────

// caseSupport 造一条用例的"公共件"：假树 + 完整 deps。
//
// `calls` 是**指针**：`record` 会 `append` 到它指向的那个切片上，只存一份副本会在扩容后
// 拿到过期的头（老数组 + 老长度）—— 结果就是 calls 看起来"少了几条"。
type caseSupport struct {
	tree  *fakeTree
	calls *[]any
	deps  toolchain.Deps
}

func newCaseSupport(t *testing.T, c *pyjson.Object) *caseSupport {
	t.Helper()
	calls := &[]any{}
	tree := newFakeTree(c, calls)
	return &caseSupport{tree: tree, calls: calls, deps: depsForBase(t, c, calls, tree)}
}

// installFace 折成 `{"value": …, "error": …}` —— 与 regen 的安装面同形
// （成功给值、失败给**掩码过类名**的用户可见文案）。
func (s *caseSupport) result(value any, err error) *pyjson.Object {
	if err != nil {
		return resultOf(pyjson.NewObjectFrom(
			pyjson.F("value", nil), pyjson.F("error", err.Error())), *s.calls)
	}
	return resultOf(pyjson.NewObjectFrom(
		pyjson.F("value", value), pyjson.F("error", nil)), *s.calls)
}

// archiveEntries 把用例的 `archive_members` 折成条目表（`extract` 组用；不落盘）。
func archiveEntries(c *pyjson.Object, kind string) []toolchain.ArchiveEntry {
	members := golden.Obj(golden.Value(c, "archive_members"))
	entries := []toolchain.ArchiveEntry{}
	for _, raw := range golden.Arr(members, kind) {
		name, _ := raw.(string)
		entries = append(entries, toolchain.ArchiveEntry{
			Name: name, Data: []byte("x"), Dir: strings.HasSuffix(name, "/")})
	}
	return entries
}

func extractCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	support := &caseSupport{calls: &[]any{}}
	kind := "tar"
	fn := golden.Str(c, "fn")
	if fn == "extract_zip" {
		kind = "zip"
	}
	plan, err := toolchain.SafePlan(archiveEntries(c, kind), int(golden.Int(c, "strip")))
	if err != nil {
		return support.result(nil, err)
	}
	names := []any{}
	for _, entry := range plan {
		names = append(names, entry.Name)
	}
	return support.result(names, nil)
}

func installCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	support := newCaseSupport(t, c)
	dest, err := toolchain.Install(support.deps, specFor(t, c), configOf(c),
		toolchain.InstallOptions{
			Progress: func(message string) {
				record(support.calls, pyjson.NewObjectFrom(pyjson.F("say", message)))
			},
			Downloader: downloaderFor(c, support.tree, support.calls),
			Timeout:    int(golden.Int(c, "timeout")),
			Version:    golden.Str(c, "version"),
			// 金标冻的是**闸门开着**时的行为（= 参考实现的行为）。
			GateEnv: func(string) string { return "1" },
		})
	return support.result(destOrNil(dest, err), err)
}

func shimCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	support := newCaseSupport(t, c)
	spec := specFor(t, c)
	switch fn := golden.Str(c, "fn"); fn {
	case "container_command":
		return support.result(
			toolchain.ContainerCommand(spec, golden.Bool(c, "mount_m2")), nil)
	case "container_command_windows":
		return support.result(
			toolchain.ContainerCommandWindows(spec, golden.Bool(c, "mount_m2")), nil)
	case "shim_script":
		return support.result(toolchain.ShimScript(spec, golden.Str(c, "fallback"),
			optionalStr(c, "wrapper")), nil)
	case "shim_script_windows":
		return support.result(toolchain.ShimScriptWindows(spec, golden.Str(c, "fallback"),
			optionalStr(c, "wrapper")), nil)
	case "shim_path":
		return support.result(toolchain.ShimPath(support.deps, spec, configOf(c),
			golden.Str(c, "platform_name")), nil)
	default:
		t.Fatalf("未知 shim fn：%q", fn)
		return nil
	}
}

func shimWriteCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	support := newCaseSupport(t, c)
	spec := specFor(t, c)
	switch fn := golden.Str(c, "fn"); fn {
	case "write_shim":
		target, err := toolchain.WriteShim(support.deps, spec, golden.Str(c, "fallback"),
			configOf(c), golden.Str(c, "platform_name"))
		return support.result(target, err)
	case "prepare_user_tool":
		dest, err := toolchain.PrepareUserTool(support.deps, spec, configOf(c),
			toolchain.InstallOptions{
				Progress: func(message string) {
					record(support.calls, pyjson.NewObjectFrom(pyjson.F("say", message)))
				},
				Downloader: downloaderFor(c, support.tree, support.calls),
				Timeout:    int(golden.Int(c, "timeout")),
				GateEnv:    func(string) string { return "1" },
			})
		return support.result(destOrNil(dest, err), err)
	case "prepare_container_shim":
		target, err := toolchain.PrepareContainerShim(support.deps, spec, configOf(c),
			golden.Str(c, "platform_name"))
		return support.result(target, err)
	default:
		t.Fatalf("未知 shim_write fn：%q", fn)
		return nil
	}
}

func projectVersionCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	support := newCaseSupport(t, c)
	root := rootOf(c)
	switch fn := golden.Str(c, "fn"); fn {
	case "normalize_java_version":
		return support.result(toolchain.NormalizeJavaVersion(pyTextValue(golden.Value(c, "text"))), nil)
	case "java_version_for":
		value, err := toolchain.JavaVersionFor(support.deps, root)
		return support.result(value, err)
	case "node_version_for":
		value, err := toolchain.NodeVersionFor(support.deps, root)
		return support.result(value, err)
	case "go_version_for":
		value, err := toolchain.GoVersionFor(support.deps, root)
		return support.result(value, err)
	case "python_version_for":
		value, err := toolchain.PythonVersionFor(support.deps, root)
		return support.result(value, err)
	default:
		t.Fatalf("未知 project_version fn：%q", fn)
		return nil
	}
}

func plansCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	support := newCaseSupport(t, c)
	opts := planOptions(t, c)
	root := rootOf(c)
	config := configOf(c)
	switch fn := golden.Str(c, "fn"); fn {
	case "installed_java_dirs":
		return support.result(toolchain.InstalledJavaDirs(support.deps, config), nil)
	case "java_plan":
		value, err := toolchain.JavaPlan(support.deps, root, config, opts)
		return support.result(value, err)
	case "node_plan":
		value, err := toolchain.NodePlan(support.deps, root, config, opts)
		return support.result(value, err)
	case "tool_plan":
		value, err := toolchain.ToolPlan(support.deps, golden.Str(c, "key"), root, config,
			golden.Str(c, "needed"), opts)
		return support.result(value, err)
	case "go_plan":
		value, err := toolchain.GoPlan(support.deps, root, config, opts)
		return support.result(value, err)
	case "python_plan":
		value, err := toolchain.PythonPlan(support.deps, root, config, opts)
		return support.result(value, err)
	default:
		t.Fatalf("未知 plans fn：%q", fn)
		return nil
	}
}

func envCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	support := newCaseSupport(t, c)
	value, err := toolchain.ToolchainEnv(support.deps, configOf(c))
	return support.result(value, err)
}

func listingCase(t *testing.T, c *pyjson.Object) *pyjson.Object {
	t.Helper()
	support := newCaseSupport(t, c)
	var value any
	var err error
	switch fn := golden.Str(c, "fn"); fn {
	case "list_installed":
		value, err = toolchain.ListInstalled(support.deps, configOf(c))
	case "remove":
		value, err = toolchain.Remove(support.deps, golden.Str(c, "key"), configOf(c))
	default:
		t.Fatalf("未知 listing fn：%q", fn)
	}
	if golden.Bool(c, "sort_calls") {
		// 参考实现遍历的是 set 字面量 → 顺序不确定；这一组冻的是**集合**（用例自己声明）。
		sortCalls(*support.calls)
	}
	return support.result(value, err)
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func planOptions(t *testing.T, c *pyjson.Object) toolchain.PlanOptions {
	t.Helper()
	opts := toolchain.PlanOptions{Prefix: golden.Str(c, "prefix")}
	if golden.Has(c, "host_version") {
		if text, ok := deepValue(golden.Value(c, "host_version")).(string); ok {
			opts.HostVersion = &text
		}
	}
	if golden.Has(c, "installed") {
		if golden.Value(c, "installed") == nil {
			opts.Installed = nil
		} else {
			table, _ := deepValue(golden.Value(c, "installed")).(map[string]any)
			out := map[string]string{}
			for key, item := range table {
				if text, ok := item.(string); ok {
					out[key] = text
				}
			}
			opts.Installed = out
		}
	}
	return opts
}

func optionalStr(c *pyjson.Object, key string) string {
	if text, ok := golden.Value(c, key).(string); ok {
		return text
	}
	return ""
}

func destOrNil(dest string, err error) any {
	if err != nil {
		return nil
	}
	return dest
}

// sortCalls 按**紧凑规范串**排序（与 regen 的 `sort_keys=True, separators=(",", ":")` 同一口径）。
func sortCalls(calls []any) {
	sort.SliceStable(calls, func(i, j int) bool {
		left, _ := pyjson.SerializeCompact(canonicalize(calls[i]))
		right, _ := pyjson.SerializeCompact(canonicalize(calls[j]))
		return left < right
	})
}

// canonicalize 把保序对象折成 map（`sort_keys=True` 的等价物），其余原样。
func canonicalize(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = canonicalize(field.Value)
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, canonicalize(entry))
		}
		return out
	}
	return value
}

func removeString(items []string, want string) []string {
	out := items[:0]
	for _, item := range items {
		if item != want {
			out = append(out, item)
		}
	}
	return out
}

// prefixes 列出 `mkdir(parents=True)` 沿途要建的目录（含自己）。
func prefixes(path string) []string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	out := []string{}
	base := ""
	if strings.HasPrefix(path, "/") {
		base = "/"
	}
	for _, part := range parts {
		if part == "" {
			continue
		}
		base = toolchain.PosixJoin(base, part)
		out = append(out, base)
	}
	return out
}

// matchGlob 复刻 `Path.glob` 在本题里的用法（`*` 不跨分隔符由 fnmatch 决定 → 这里同口径）。
func matchGlob(name, pattern string) bool {
	return globMatch(pattern, name)
}

func globMatch(pattern, name string) bool {
	// 只支持用例用到的那一种模式：含 `*`（可跨 `/`，与 Python 的 fnmatch 一致）。
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == name
	}
	if !strings.HasPrefix(name, parts[0]) {
		return false
	}
	name = name[len(parts[0]):]
	for index := 1; index < len(parts)-1; index++ {
		position := strings.Index(name, parts[index])
		if position < 0 {
			return false
		}
		name = name[position+len(parts[index]):]
	}
	return strings.HasSuffix(name, parts[len(parts)-1])
}
