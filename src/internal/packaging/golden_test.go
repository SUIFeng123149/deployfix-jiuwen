package packaging_test

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/pyjson"
)

// `packaging.py::find_engine_bundle` 金标重放（P2 第十九块）。
//
// 这一层冻的是"界面「首次推送引擎」预填什么"的**全部可观察语义**：候选顺序的七段、
// `sorted(..., reverse=True)` 的倒序、目录候选要求 `bundle.json`、zip 候选要求 `.zip` 后缀
// （`.ZIP` 不命中）、`size_mb` 的两位舍入、`version_of` 的四种失败形状（读不到 / 非法 JSON /
// 不是表 / zip 里没这个条目），以及找不到时的完整候选清单与提示文案。
//
// **注入面**（与 regen 侧一一对应）：假 `BundleFS`（is_dir/is_file/exists/stat/read_text/
// glob/rglob/resolve）/ 假 `ReadZip` / 假 `Environ` / 假 `Executable` / 假 `ModuleFile` /
// 假 `Cwd`。**一次真读盘都没有** —— 生产装配是只读的（不写盘、不起子进程、不出网）。
func TestGoldenPackaging(t *testing.T) {
	cases, expected, err := golden.Load("packaging")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("packaging")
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
		fake := newPackFake(c)
		result := fake.deps().FindEngineBundle(findOptions(c))
		got := pyjson.NewObjectFrom(
			pyjson.F("result", result),
			pyjson.F("calls", callsToAny(fake.calls)),
		)
		if _, overridden := allowed[id]; overridden {
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, packShorten(wantCanon, 900),
				packShorten(gotCanon, 900))
		}
	}
	if seen != 24 {
		t.Errorf("金标里共有 24 条用例，实际遍历到 %d 条", seen)
	}
}

// TestPackagingConstants 常量表也是契约：清单名与 schema 号（改一个字母界面就认不出包）。
func TestPackagingConstants(t *testing.T) {
	_, expected, err := golden.Load("packaging")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	want := golden.Obj(golden.Value(expected, "constants"))
	if want == nil {
		t.Fatal("金标里没有 constants")
	}
	got := packaging.Constants()
	if pyjson.CanonicalString(got) != pyjson.CanonicalString(want) {
		t.Errorf("常量表与参考实现不一致\n  参考: %s\n  Go  : %s",
			pyjson.CanonicalString(want), pyjson.CanonicalString(got))
	}
}

// TestFindEngineBundleKeepsKeyOrder 键序是契约（响应体直接给它）。
//
// 值级金标走 `CanonicalString`（按 key 排序）→ 把 `found` 与 `path` 换位它**一条都不红**（§10.4 第 107 条）。
func TestFindEngineBundleKeepsKeyOrder(t *testing.T) {
	deps := packaging.Deps{
		FS:         emptyFS{},
		ReadZip:    func(string, string) ([]byte, error) { return nil, fmt.Errorf("没有") },
		Environ:    func(string) (string, bool) { return "", false },
		Executable: func() string { return "" },
		ModuleFile: func() string { return "" },
		Cwd:        func() string { return "" },
	}
	deps.Require()
	got := deps.FindEngineBundle(packaging.FindOptions{UseRoots: true})
	want := "found,path,version,size_mb,candidates,hint"
	keys := []string{}
	for _, field := range got.Fields() {
		keys = append(keys, field.Key)
	}
	if strings.Join(keys, ",") != want {
		t.Errorf("响应体键序被改了\n  参考: %s\n  Go  : %s", want, strings.Join(keys, ","))
	}
}

// ── 逐条用例分发（与 regen 的 `dispatch` 一一对应）──────────────────────────

func findOptions(c *pyjson.Object) packaging.FindOptions {
	value := golden.Value(c, "roots")
	opts := packaging.FindOptions{}
	if value != nil {
		opts.UseRoots = true
		for _, item := range golden.Arr(c, "roots") {
			if text, ok := item.(string); ok {
				opts.Roots = append(opts.Roots, text)
			}
		}
	}
	for _, item := range golden.Arr(c, "extra") {
		if text, ok := item.(string); ok {
			opts.Extra = append(opts.Extra, text)
		}
	}
	return opts
}

// ── 假件 ────────────────────────────────────────────────────────────────────

type packFake struct {
	dirs       map[string]bool
	dirOrder   []string
	files      map[string]packFile
	fileOrder  []string
	zips       map[string]map[string]string
	environ    map[string]string
	executable string
	moduleFile string
	cwd        string
	calls      []*pyjson.Object
}

type packFile struct {
	size int64
	text *string
}

func newPackFake(c *pyjson.Object) *packFake {
	fake := &packFake{dirs: map[string]bool{}, files: map[string]packFile{},
		zips: map[string]map[string]string{}, environ: map[string]string{},
		executable: golden.Str(c, "executable"), moduleFile: golden.Str(c, "module_file"),
		cwd: golden.Str(c, "cwd")}
	if fake.executable == "" {
		fake.executable = "/usr/bin/python3"
	}
	if fake.moduleFile == "" {
		fake.moduleFile = "/repo/src/deployfix/packaging.py"
	}
	if fake.cwd == "" {
		fake.cwd = "/repo"
	}
	spec := golden.Obj(golden.Value(c, "fs"))
	if spec != nil {
		for _, item := range golden.Arr(spec, "dirs") {
			if text, ok := item.(string); ok {
				fake.dirs[text] = true
				fake.dirOrder = append(fake.dirOrder, text)
			}
		}
		if files := golden.Obj(golden.Value(spec, "files")); files != nil {
			for _, field := range files.Fields() {
				meta := golden.Obj(field.Value)
				entry := packFile{}
				if meta != nil {
					entry.size = golden.Int(meta, "size")
					if golden.Has(meta, "text") {
						text := golden.Str(meta, "text")
						entry.text = &text
					}
				}
				fake.files[field.Key] = entry
				fake.fileOrder = append(fake.fileOrder, field.Key)
			}
		}
	}
	if zips := golden.Obj(golden.Value(c, "zips")); zips != nil {
		for _, field := range zips.Fields() {
			table := golden.Obj(field.Value)
			entries := map[string]string{}
			if table != nil {
				for _, entry := range table.Fields() {
					text, _ := entry.Value.(string)
					entries[entry.Key] = text
				}
			}
			fake.zips[field.Key] = entries
		}
	}
	if env := golden.Obj(golden.Value(c, "env")); env != nil {
		for _, field := range env.Fields() {
			text, _ := field.Value.(string)
			fake.environ[field.Key] = text
		}
	}
	return fake
}

func (f *packFake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *packFake) deps() packaging.Deps {
	return packaging.Deps{
		FS:         f,
		ReadZip:    f.readZip,
		Environ:    func(name string) (string, bool) { return f.environValue(name) },
		Executable: func() string { return f.executable },
		ModuleFile: func() string { return f.moduleFile },
		Cwd:        func() string { f.record(pyjson.F("cwd", true)); return f.cwd },
	}
}

// environValue 记 `which 环境变量`（regen 侧的假 `os.environ.get` 每次都记一笔）。
func (f *packFake) environValue(name string) (string, bool) {
	value, present := f.environ[name]
	if present {
		f.record(pyjson.F("environ", name))
		return value, true
	}
	f.record(pyjson.F("environ", name))
	return "", false
}

func (f *packFake) Resolve(path string) string { return path }

func (f *packFake) IsDir(path string) bool {
	f.record(pyjson.F("is_dir", path))
	return f.dirs[path]
}

func (f *packFake) IsFile(path string) bool {
	f.record(pyjson.F("file", path))
	_, present := f.files[path]
	return present
}

func (f *packFake) Exists(path string) bool {
	f.record(pyjson.F("exists", path))
	if f.dirs[path] {
		return true
	}
	_, present := f.files[path]
	return present
}

func (f *packFake) StatSize(path string) (int64, bool) {
	f.record(pyjson.F("stat", path))
	entry, present := f.files[path]
	if !present {
		return 0, false
	}
	return entry.size, true
}

func (f *packFake) ReadText(path string) (string, error) {
	f.record(pyjson.F("read", path))
	entry, present := f.files[path]
	if !present || entry.text == nil {
		return "", fmt.Errorf("No such file or directory: %s", path)
	}
	return *entry.text, nil
}

func (f *packFake) Glob(base string, pattern string) []string {
	f.record(pyjson.F("glob", []any{base, pattern}))
	if !f.dirs[base] {
		return []string{}
	}
	out := []string{}
	// **声明序**（`dirs` 数组在前、`files` 的键序在后 —— 与 regen 侧 `Tree.order` 同构）。
	for _, name := range append(append([]string{}, f.dirOrder...), f.fileOrder...) {
		if filepath.Dir(name) != base {
			continue
		}
		matched, err := filepath.Match(pattern, filepath.Base(name))
		if err == nil && matched {
			out = append(out, name)
		}
	}
	sort.Strings(out) // `Path.glob` 自己就是按名字排的
	return out
}

func (f *packFake) RGlob(base string, pattern string) []string {
	f.record(pyjson.F("rglob", []any{base, pattern}))
	out := []string{}
	for _, name := range append(append([]string{}, f.dirOrder...), f.fileOrder...) {
		if strings.HasPrefix(name, base+"/") {
			out = append(out, name)
		}
	}
	return out
}

func (f *packFake) readZip(zipPath string, name string) ([]byte, error) {
	f.record(pyjson.F("zip", []any{zipPath}))
	entries, present := f.zips[zipPath]
	if !present {
		return nil, fmt.Errorf("zipfile.BadZipFile: %s", zipPath)
	}
	f.record(pyjson.F("zip_open", []any{name}))
	text, hit := entries[name]
	if !hit {
		return nil, fmt.Errorf("KeyError: %s", name)
	}
	return []byte(text), nil
}

// emptyFS 键序单测用的空文件系统。
type emptyFS struct{}

func (emptyFS) Resolve(path string) string      { return path }
func (emptyFS) IsDir(string) bool               { return false }
func (emptyFS) IsFile(string) bool              { return false }
func (emptyFS) Exists(string) bool              { return false }
func (emptyFS) StatSize(string) (int64, bool)   { return 0, false }
func (emptyFS) ReadText(string) (string, error) { return "", fmt.Errorf("没有") }
func (emptyFS) Glob(string, string) []string    { return nil }
func (emptyFS) RGlob(string, string) []string   { return nil }

func callsToAny(items []*pyjson.Object) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func packShorten(text string, limit int) string {
	if len([]rune(text)) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}
