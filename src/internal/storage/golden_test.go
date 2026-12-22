package storage_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/storage"
)

// 存储位置（`storage.py`）的金标（P1 第十一包）。
//
// **三条纪律在这里**：**如实回报**（磁盘上有什么就说什么）、**失败一步不动**（迁移失败时指针不改、
// 旧数据不删）、**只删自己能确认的垃圾**（`_MEI*`/`deployfix-*`，绝不碰第三方目录）。
//
// 真文件系：目录树、临时残留、迁移的源与目标是**真造出来的**；只有"机器相关"的输入
// （数据目录 / 安装根 / 临时目录 / 占用者查询 / 指针写入）是注入的。
func TestGoldenStorage(t *testing.T) {
	cases, expected, err := golden.Load("storage")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	root := t.TempDir()

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		compareJSON(t, "MIGRATE_ITEMS", stringsToAny(storage.MigrateItems),
			golden.Value(want, "MIGRATE_ITEMS"))
	})

	t.Run("human", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "human"))
		for _, field := range want.Fields() {
			size, err := strconv.ParseInt(field.Key, 10, 64)
			if err != nil {
				t.Fatalf("金标键不是整数：%q", field.Key)
			}
			compareJSON(t, field.Key, storage.Human(size), field.Value)
		}
	})

	t.Run("dir_size", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "dir_size"))
		for _, raw := range golden.Arr(cases, "dir_size_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := filepath.Join(root, "size-"+id)
			makeTree(t, caseDir, golden.Obj(golden.Value(c, "tree")))
			got := map[string]any{"size": storage.DirSize(caseDir)}
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("junk_dirs", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "junk_dirs"))
		for _, raw := range golden.Arr(cases, "junk_dirs_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := filepath.Join(root, "junk-"+id)
			makeTree(t, caseDir, golden.Obj(golden.Value(c, "tree")))
			names := []any{}
			for _, path := range storage.JunkDirs(caseDir) {
				names = append(names, filepath.Base(path))
			}
			compareJSON(t, id, names, golden.Value(want, id))
		}
	})

	t.Run("busy_names", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "busy_names"))
		for _, raw := range golden.Arr(cases, "busy_names_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			platform := golden.Str(c, "platform")
			var got map[string]string
			if strings.HasPrefix(platform, "win") {
				got = storage.ParseBusyNames(golden.Str(c, "cim"))
			} else {
				got = map[string]string{} // 非 Windows：`_busy_names` 直接返回空表
			}
			compareJSON(t, id, stringMapAny(got), golden.Value(want, id))
		}
	})

	t.Run("footprint", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "footprint"))
		for _, raw := range golden.Arr(cases, "footprint_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := filepath.Join(root, "fp-"+id)
			home := filepath.Join(caseDir, "home")
			install := filepath.Join(caseDir, "install")
			temp := filepath.Join(caseDir, "temp")
			makeTree(t, home, golden.Obj(golden.Value(c, "home_tree")))
			makeTree(t, install, golden.Obj(golden.Value(c, "install_tree")))
			makeTree(t, temp, golden.Obj(golden.Value(c, "temp_tree")))
			link := golden.Str(c, "pointer")
			if link == "" {
				link = filepath.Join(caseDir, "home.txt")
			} else {
				link = strings.ReplaceAll(link, "<TMP>", root)
			}
			environ := map[string]string{}
			if golden.Has(c, "environ_home") {
				environ["DEPLOYFIX_HOME"] = home
			}
			if golden.Has(c, "install_tree") {
				environ["LOCALAPPDATA"] = caseDir
			}
			deps := storage.System()
			deps.Environ = func() map[string]string { return environ }
			deps.TempDir = func() string { return temp }
			deps.AppDir = func() string { return home }
			deps.HomePointer = link
			deps.DefaultHome = filepath.Join(caseDir, "default-home")
			if golden.Bool(c, "pointer_exists") {
				writeText(t, link, "pointer")
			}
			got := maskConn(deps.Footprint(), root)
			compareJSON(t, id, got, golden.Value(want, id))
		}
	})

	t.Run("cleanup", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "cleanup"))
		for _, raw := range golden.Arr(cases, "cleanup_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := filepath.Join(root, "cl-"+id)
			temp := filepath.Join(caseDir, "temp")
			makeTree(t, temp, golden.Obj(golden.Value(c, "temp_tree")))
			busy := map[string]string{}
			if spec := golden.Obj(golden.Value(c, "busy")); spec != nil {
				for _, field := range spec.Fields() {
					busy[field.Key] = golden.Str(spec, field.Key)
				}
			}
			deps := storage.System()
			deps.Environ = func() map[string]string { return map[string]string{} }
			deps.TempDir = func() string { return temp }
			deps.BusyNames = func() map[string]string { return busy }
			result := deps.CleanupTemp(golden.Bool(c, "dry_run"))
			entries, _ := os.ReadDir(temp)
			leftovers := []any{}
			for _, entry := range entries {
				leftovers = append(leftovers, entry.Name())
			}
			result["leftovers"] = leftovers
			compareJSON(t, id, maskConn(result, root), golden.Value(want, id))
		}
	})

	t.Run("migrate", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "migrate"))
		for _, raw := range golden.Arr(cases, "migrate_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			caseDir := filepath.Join(root, "mg-"+id)
			src := filepath.Join(caseDir, "src")
			makeTree(t, src, golden.Obj(golden.Value(c, "source_tree")))
			target := strings.ReplaceAll(golden.Str(c, "target"), "<TMP>", root)
			if golden.Bool(c, "target_is_file") {
				writeText(t, target, "i am a file")
			}
			pointerCalls := []any{}
			deps := storage.System()
			deps.Environ = func() map[string]string { return map[string]string{} }
			deps.AppDir = func() string { return src }
			deps.SetHomePointer = func(path string) error {
				pointerCalls = append(pointerCalls, path)
				return nil
			}
			result := deps.Migrate(target, !golden.Has(c, "move") || golden.Bool(c, "move"),
				golden.Bool(c, "dry_run"))
			result["pointer_calls"] = pointerCalls
			if info, err := os.Stat(target); err == nil && info.IsDir() {
				result["target_tree"] = treeEntries(target)
			}
			if info, err := os.Stat(src); err == nil && info.IsDir() {
				result["source_tree"] = treeEntries(src)
			}
			compareJSON(t, id, maskConn(result, root), golden.Value(want, id))
		}
	})
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

// makeTree 按 `{相对路径: 字节数}` 造真目录树（值也可以是对象 → 嵌套；`null` → 空目录）。
func makeTree(t *testing.T, base string, spec *pyjson.Object) {
	t.Helper()
	if spec == nil {
		return
	}
	for _, field := range spec.Fields() {
		path := filepath.Join(base, filepath.FromSlash(field.Key))
		switch value := field.Value.(type) {
		case *pyjson.Object:
			if err := os.MkdirAll(path, 0o777); err != nil {
				t.Fatalf("建目录失败：%v", err)
			}
			makeTree(t, path, value)
		case nil:
			if err := os.MkdirAll(path, 0o777); err != nil {
				t.Fatalf("建目录失败：%v", err)
			}
		default:
			if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
				t.Fatalf("建父目录失败：%v", err)
			}
			size := int(golden.Int(objOf(map[string]any{"v": value}), "v"))
			if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
				t.Fatalf("写文件失败：%v", err)
			}
		}
	}
}

// treeEntries 目录下的相对路径清单（排序）——迁移的源/目标清单。
func treeEntries(base string) []any {
	out := []any{}
	_ = filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || path == base {
			return nil
		}
		rel, relErr := filepath.Rel(base, path)
		if relErr != nil {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	sortStrings(out)
	return out
}

func sortStrings(items []any) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && toText(items[j]) < toText(items[j-1]); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

func toText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}
