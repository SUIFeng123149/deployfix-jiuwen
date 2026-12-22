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

// 装配守卫 —— **本包的形态与别的包相反，是有意的**。
//
// 别的包（`internal/web` / `internal/deps` / …）在装配守卫里逐项点名"注入点非 nil + 缺一个
// 必须 panic 且点名"；`internal/pyjson` **一个注入点都没有**（纯函数：不读机器 / 不写机器 /
// 不起子进程 / 不出网 / 不读时钟），所以那句守卫在这里的形态是**反向的**：
// 逐字钉住"这一层确实没有机器面"。
//
// 为什么"没有"也要有守卫（go-lessons 第 176 / 193 条：**没有原语可挂的闸门不许造**）：
// 反过来说，"这一轮决定不造闸门"这个结论必须有一条测试兜着 —— 否则以后有人顺手加一句
// `os.Getenv`，本层就悄悄有了一个**没挂闸门的原语**，而"零机器面"这句话
// **没有任何测试看得出来**（金标只冻 `FormatFloat` 的字节，冻不住"这一层碰不碰机器"）。
//
// 判据 = **生产源码（非 `_test.go`）的 import 只许出现在白名单里**。
// 用 import 白名单而不是"扫 `os.Getenv` 字符串"：后者会被注释/字符串字面量误伤，
// 而 Go 里任何机器访问**必须**先 import 那个包 ⇒ 白名单是充分且精确的。

// machineFreeImports 是这一层允许出现的**全部** import（多一个就必须先想清楚"它算不算机器面"）。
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

// TestProductionSourcesHaveNoMachineFace 逐文件核对 import 白名单（**生产源码**，不含 `_test.go`）。
func TestProductionSourcesHaveNoMachineFace(t *testing.T) {
	dir := pyjsonPackageDir(t)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读包目录失败：%v", err)
	}
	fset := token.NewFileSet()
	seen := map[string]string{} // import 路径 → 用到它的文件（去重后报告）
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

// TestSourcesDoNotMentionGateFamily 本包**不许出现任何闸门环境变量名**。
//
// 判据（go-lessons 第 176 / 193 条）：闸门挂在生产原语上；这一层没有原语 ⇒ 不该有闸门。
// 出现 `DEPLOYFIX_` 就说明有人在这里造了一道"没有原语可挂的闸门"（= 一条假的已防护证据）。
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

// TestGoldenCasesStayMachineFree 金标的用例表里不许出现机器值（home/用户名/主机名/路径）。
//
// 这一域是**纯函数域**：用例是手写的字面量，结果只跟"输入的字面量"有关。
// 一旦 cases.json 里出现绝对路径或机器名，金标就变成"与机器有关"的了
// （那种域必须走 `<REAL_HOME>` + 掩码那一套，见别的域）。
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
