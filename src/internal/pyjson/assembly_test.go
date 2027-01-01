package pyjson_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var machineFreeImports = map[string]string{
	"bytes":         "拼字符串（CanonicalString 用）",
	"encoding/json": "JSON 词法/解析（`json.Number` 那一档靠它）",
	"fmt":           "错误文案",
	"io":            "`io.EOF`（Decode 判定尾随内容用；**不是** `io/ioutil` 那种文件面）",
	"math":          "NaN / Inf 判定与常量",
	"math/big":      "整数字面量（`IntLiteral`，不丢精度）",
	"reflect":       "把 TOML/JSON 解出来的容器归一（`reflectJSONish`）",
	"sort":          "map 键排序",
	"strconv":       "整数/浮点 → 文本（`FormatFloat` 的地基）",
	"strings":       "字符串处理",
}

func TestProductionSourcesHaveNoMachineFace(t *testing.T) {
	dir := pyjsonPackageDir(t)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读包目录失败：%v", err)
	}
	fset := token.NewFileSet()
	seen := map[string]string{}
	files := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files++
		path := filepath.Join(dir, name)
		parsed, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", name, err)
		}
		for _, spec := range parsed.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s 的 import 字面量读不出来：%v", name, err)
			}
			if _, ok := machineFreeImports[imported]; !ok {
				seen[imported] = name
			}
		}
	}
	if files == 0 {
		t.Fatal("一个生产源码都没扫到（守卫本身失效了）")
	}
	if len(seen) > 0 {
		bad := make([]string, 0, len(seen))
		for imported, name := range seen {
			bad = append(bad, imported+"（"+name+"）")
		}
		sort.Strings(bad)
		t.Errorf("internal/pyjson 出现了白名单外的 import：%s\n"+
			"这一层是纯函数层（零机器面）；真要引机器面，就必须先给它配一道闸门\n"+
			"（并且把这份白名单与 docs 一起改），不许静默多一个没挂闸门的原语。", strings.Join(bad, "、"))
	}
}

func TestSourcesDoNotMentionGateFamily(t *testing.T) {
	dir := pyjsonPackageDir(t)
	text := readProductionSources(t, dir)
	if strings.Contains(text, "DEPLOYFIX_") {
		t.Error("internal/pyjson 的生产源码里出现了 DEPLOYFIX_ 环境变量名 —— " +
			"本层没有可挂闸门的原语，不许造闸门（go-lessons 第 176 / 193 条）")
	}
	if strings.Contains(text, "Getenv") {
		t.Error("internal/pyjson 的生产源码里出现了 Getenv —— 读环境就是机器面，" +
			"要么去掉它，要么把 `machineFreeImports` 与这份守卫一起改（并说明挂了哪道闸门）")
	}
}

func TestGoldenCasesStayMachineFree(t *testing.T) {
	root := filepath.Clean(filepath.Join(pyjsonPackageDir(t), "..", ".."))
	raw, err := os.ReadFile(filepath.Join(root, "testdata", "golden", "pyjson", "cases.json"))
	if err != nil {
		t.Fatalf("读 cases.json 失败：%v", err)
	}
	text := string(raw)
	for _, needle := range []string{"/home/", "/Users/", `C:\\`, "\\\\wsl"} {
		if strings.Contains(text, needle) {
			t.Errorf("cases.json 里出现了机器路径 %q —— 本域是纯函数域，用例只能是字面量", needle)
		}
	}
}

// ── 小工具 ────────────────────────────────────────────────────────────────────
func pyjsonPackageDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("定位本测试文件失败")
	}
	return filepath.Dir(file)
}

func readProductionSources(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读包目录失败：%v", err)
	}
	var b strings.Builder
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("读 %s 失败：%v", name, err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.String()
}
