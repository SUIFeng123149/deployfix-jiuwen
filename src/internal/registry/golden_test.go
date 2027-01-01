package registry_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/goldentest"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/registry"
)

func TestGoldenRegistry(t *testing.T) {
	cases, expected, err := golden.Load("registry")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	readWant := golden.Obj(golden.Value(expected, "read"))
	writeWant := golden.Obj(golden.Value(expected, "write"))

	t.Run("python_writes_go_reads", func(t *testing.T) {
		for _, raw := range golden.Arr(cases, "read_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			kind := kindOf(golden.Str(c, "kind"))
			t.Run(id, func(t *testing.T) {
				home := t.TempDir()
				rawText, hasRaw := golden.Value(c, "raw").(string)
				if hasRaw {
					writeFile(t, kind.Path(home), rawText)
				}
				items, err := kind.Load(home)
				if err != nil {
					t.Fatalf("load 不该报错：%v", err)
				}
				want := golden.Obj(golden.Value(readWant, id))

				// 读出来的行（逐字段 dump）
				compareJSON(t, "rows", dumpItems(items), golden.Value(want, "rows"))
				// 派生语义：全部启动命令（去重后的）与全部已知端口
				compareJSON(t, "views", viewsOf(kind, items), golden.Value(want, "views"))
				if !hasRaw {
					return // 文件不存在时不动磁盘（与 regen 的 resave 行为一致：save 会新建）
				}
				if err := kind.Save(home, items, "2026-09-18T00:00:00Z"); err != nil {
					t.Fatalf("save 失败：%v", err)
				}
				saved := readFile(t, kind.Path(home))
				compareCanon(t, "resaved", saved, golden.Str(want, "resaved_canon"))
			})
		}
	})

	t.Run("go_writes_python_reads", func(t *testing.T) {
		ref := goldentest.PyRefDir(t)
		env := goldentest.PyEnv(ref)
		script := filepath.Join(golden.Dir("registry"), "readback.py")
		for _, raw := range golden.Arr(cases, "write_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			kind := kindOf(golden.Str(c, "kind"))
			t.Run(id, func(t *testing.T) {
				home := t.TempDir()
				items := make([]*registry.Item, 0)
				for _, spec := range golden.Arr(c, "items") {
					items = append(items, itemFromSpec(kind, golden.Obj(spec)))
				}
				if err := kind.Save(home, items, "2026-09-18T00:00:00Z"); err != nil {
					t.Fatalf("save 失败：%v", err)
				}
				out, err := proc.RunText([]string{"python3", script, "--kind", kind.Name,
					"--path", kind.Path(home)}, proc.Options{Env: env})
				if out.ReturnCode != 0 {
					t.Fatalf("真 Python 读失败（rc=%d）：%s", out.ReturnCode, out.Stderr)
				}
				decoded, err := pyjson.Decode([]byte(out.Stdout))
				if err != nil {
					t.Fatalf("readback 的输出不是 JSON：%v\n%s", err, out.Stdout)
				}
				payload, _ := decoded.(*pyjson.Object)
				want := golden.Obj(golden.Value(writeWant, id))
				compareJSON(t, "rows(经真 Python 读回)", payloadValue(payload, "rows"),
					golden.Value(want, "rows"))
				compareJSON(t, "views(经真 Python 读回)", payloadValue(payload, "views"),
					golden.Value(want, "views"))
			})
		}
	})
}

func kindOf(name string) registry.Kind {
	if name == "procs" {
		return registry.Procs
	}
	return registry.Deployed
}

// dumpItems 逐行 `Dump()`（= Python 的 `to_dict()`：字段按声明序、缺的补默认值）。
func dumpItems(items []*registry.Item) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item.Dump())
	}
	return out
}

func viewsOf(kind registry.Kind, items []*registry.Item) []any {
	out := []any{}
	if kind.Name != registry.Deployed.Name {
		return out
	}
	for _, item := range items {
		commands := registry.StartCommands(item)
		cmdList := make([]any, 0, len(commands))
		for _, cmd := range commands {
			inner := make([]any, 0, len(cmd))
			for _, token := range cmd {
				inner = append(inner, token)
			}
			cmdList = append(cmdList, inner)
		}
		ports := registry.KnownPorts(item)
		portList := make([]any, 0, len(ports))
		for _, port := range ports {
			portList = append(portList, port)
		}
		out = append(out, map[string]any{"start_commands": cmdList, "known_ports": portList})
	}
	return out
}

func itemFromSpec(kind registry.Kind, spec *pyjson.Object) *registry.Item {
	item := registry.NewItem(kind)
	if spec == nil {
		return item
	}
	for _, f := range spec.Fields() {
		item.Set(f.Key, f.Value)
	}
	return item
}

func payloadValue(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func compareCanon(t *testing.T, label string, saved []byte, wantCanon string) {
	t.Helper()
	decoded, err := pyjson.Decode(saved)
	if err != nil {
		t.Fatalf("%s：写出来的文件不是合法 JSON：%v", label, err)
	}
	obj, _ := decoded.(*pyjson.Object)
	if obj != nil {
		obj.Delete("updated_at") // 必然不同：写入时刻
	}
	if got := pyjson.CanonicalString(obj); got != wantCanon {
		t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantCanon, got)
	}
}

func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText != wantText {
		t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
	}
}

func writeFile(t *testing.T, path string, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读文件失败：%v", err)
	}
	return data
}

var _ = json.Valid
var _ = strings.TrimSpace
