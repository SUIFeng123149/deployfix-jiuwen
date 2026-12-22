// 命令：37 —— P3 第七块（`internal/pyjson` 的**浮点文本**与 Python `repr(float)` / `json.dumps`
// 逐字节一致）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（这一层有没有偷偷长出机器面、真机上的那一份金标
// 用真解码器读出来还对不对、两个平台给的是不是同一批字节）—— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：testdata/golden/pyjson/…）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p3_7/build_37.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p3_7\accept_37.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// 这个程序做五件事（**全程零出网、零子进程、零写盘、零临时目录**：只读仓库里的两份金标
// 与本包的源码文本，其余全在内存里算）：
//
//	① 契约复算（真机）：cases.json 的 57 条用例逐条用**生产代码**复算，与已提交的
//	   expected.json 对账（两侧都折成 `CanonicalString`，比的仍是同一份规范文本）；
//	② **独立复核**（不读金标）：程序内自带第二来源的期望表（CPython 3.10.12 实测，
//	   量法见 `_scratch/round_p3_7/probe_ref_float.py`）—— 用金标验金标是假证据；
//	③ 真路径：`Serialize` / `SerializeCompact` / `Indent` 里嵌浮点（含非有限值**不报错**）
//	   以及 `json.Number` 那一档（第 158 条同族）不被折进浮点格式化；
//	④ 诚实登记：本层**没有可挂闸门的原语**（纯函数）⇒ 本轮**不新增闸门**
//	   （`go-lessons.md` 第 176 / 193 条：没有原语可挂的闸门不许造）—— 这里 WARN 写明，
//	   并逐字核对"生产源码的 import 白名单"（零机器面）在**真机的同一份源码**上仍然成立；
//	⑤ 掩码自查：已提交金标与用例表里都没有这台机器的 home / 用户名 / 主机名，也没有机器路径。
package main

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

var failures []string

var maskList []string

// check 记一条判据（`detail` 可省：只判真假的那几条不需要额外说明）。
func check(name string, ok bool, detail ...string) {
	text := ""
	if len(detail) > 0 {
		text = detail[0]
	}
	if ok {
		fmt.Printf("PASS  %s\n", mask(name))
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", mask(name), mask(text))
}

// mask 把"这台机器"的 home / 用户名从输出里掩掉（验收日志本身也不许泄漏）。
func mask(text string) string {
	out := text
	for _, needle := range maskList {
		if needle != "" {
			out = strings.ReplaceAll(out, needle, "<MASKED>")
		}
	}
	return out
}

func main() {
	maskList = sensitiveValues()
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", mask(err.Error()))
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "pyjson")
	fmt.Printf("平台：%s/%s\n金标：%s\n", runtime.GOOS, runtime.GOARCH, mask(goldenDir))

	cases := loadObject(filepath.Join(goldenDir, "cases.json"))
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))

	checkContract(cases, expected, goldenDir)
	checkIndependentRepr()
	checkRealPaths()
	checkNoMachineFace(root)
	checkGoldenIsMachineFree(goldenDir)

	fmt.Println()
	if len(failures) == 0 {
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）: %s\n", len(failures), mask(strings.Join(failures, " / ")))
	os.Exit(1)
}

func sensitiveValues() []string {
	out := []string{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = append(out, home)
	}
	for _, name := range []string{"USERNAME", "USER", "LOGNAME"} {
		if value := os.Getenv(name); value != "" && len(value) >= 3 {
			out = append(out, value)
		}
	}
	if host, err := os.Hostname(); err == nil && len(host) >= 3 {
		out = append(out, host)
	}
	return out
}

// ── ① 契约复算（真机上把 57 条用例走一遍生产代码）──────────────────────────────

func checkContract(cases *pyjson.Object, expected *pyjson.Object, goldenDir string) {
	bucket := objectOf(valueOf(expected, "cases"))
	if bucket == nil {
		check("①.1 读 expected.json 的 cases", false, "金标里没有 cases")
		return
	}
	rows := arrayOf(valueOf(cases, "cases"))
	check("①.1 用例条数 = 57（与 golden_test.go 的 wantCases 同一口径）", len(rows) == 57,
		"实际 "+strconv.Itoa(len(rows))+" 条")
	if len(rows) != 57 {
		return
	}

	mismatched := []string{}
	for _, raw := range rows {
		row := objectOf(raw)
		id := stringOf(row, "id")
		want := objectOf(valueOf(bucket, id))
		if want == nil {
			mismatched = append(mismatched, id+"(金标里没有)")
			continue
		}
		got, err := replay(row)
		if err != nil {
			mismatched = append(mismatched, id+"("+err.Error()+")")
			continue
		}
		gotCanon := pyjson.CanonicalString(got)
		wantCanon := pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			mismatched = append(mismatched, id+"\n    Go  : "+shorten(gotCanon, 200)+
				"\n    参考: "+shorten(wantCanon, 200))
		}
	}
	check("①.2 真机复算 57/57 与已提交金标一致", len(mismatched) == 0,
		strings.Join(mismatched, "\n  "))

	// 关键判据单独点名（不依赖上面那次循环的计数 —— 一条红不该只表现为"57 少了 1"）。
	for _, row := range []struct{ id, want string }{
		{"f_1e15", "1000000000000000.0"},
		{"f_1e16", "1e+16"},
		{"f_1e_minus_4", "0.0001"},
		{"f_1e_minus_5", "1e-05"},
		{"f_neg_zero", "-0.0"},
		{"f_2pow53", "9007199254740992.0"},
		{"f_denorm_min", "5e-324"},
		{"f_max", "1.7976931348623157e+308"},
		{"nf_nan", "NaN"},
		{"nf_inf", "Infinity"},
		{"nf_neg_inf", "-Infinity"},
	} {
		result := objectOf(valueOf(objectOf(valueOf(bucket, row.id)), "result"))
		text := stringOf(result, "repr")
		if text == "" {
			text = stringOf(result, "dumps")
		}
		check("①.3 金标 "+row.id+" = "+row.want, text == row.want, "金标里是 "+text)
	}

	check("①.4 本域没有 allowed_differences.json（字节兼容是硬契约，不是例外）",
		!exists(filepath.Join(goldenDir, "allowed_differences.json")), "")
}

// replay 走**生产代码**复算一条用例（与 internal/pyjson/golden_test.go 的分派一一对应）。
func replay(row *pyjson.Object) (*pyjson.Object, error) {
	fn := stringOf(row, "fn")
	emptyCalls := []any{}
	switch fn {
	case "float_text":
		value, err := caseFloat(row)
		if err != nil {
			return nil, err
		}
		dumps, err := pyjson.Serialize(value)
		if err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(
				pyjson.F("repr", pyjson.FormatFloat(value)),
				pyjson.F("dumps", dumps))),
			pyjson.F("calls", emptyCalls)), nil

	case "in_object":
		value, err := caseFloat(row)
		if err != nil {
			return nil, err
		}
		obj := pyjson.NewObjectFrom(pyjson.F("v", value))
		spaced, err := pyjson.Serialize(obj)
		if err != nil {
			return nil, err
		}
		compact, err := pyjson.SerializeCompact(obj)
		if err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(
				pyjson.F("spaced", spaced), pyjson.F("compact", compact))),
			pyjson.F("calls", emptyCalls)), nil

	case "nonfinite_text":
		value, err := strconv.ParseFloat(stringOf(row, "literal"), 64)
		if err != nil {
			return nil, err
		}
		dumps, err := pyjson.Serialize(value)
		if err != nil {
			return nil, err
		}
		inObject, err := pyjson.Serialize(pyjson.NewObjectFrom(pyjson.F("v", value)))
		if err != nil {
			return nil, err
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(
				pyjson.F("dumps", dumps), pyjson.F("in_object", inObject))),
			pyjson.F("calls", emptyCalls)), nil

	case "bad_literal":
		if _, err := strconv.ParseFloat(stringOf(row, "literal"), 64); err == nil {
			return nil, fmt.Errorf("垃圾字面量被静默接受了")
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))),
			pyjson.F("calls", emptyCalls)), nil

	default:
		return nil, fmt.Errorf("未知 fn：%s", fn)
	}
}

// caseFloat 取用例里的浮点真值：JSON 解出来是 `json.Number`（`pyjson.Decode` 的 `UseNumber`）
// —— 这一档必须**显式**写出来（`go-lessons.md` 第 158 条：漏一档 = 静默失效）。
func caseFloat(row *pyjson.Object) (float64, error) {
	switch value := valueOf(row, "value").(type) {
	case json.Number:
		return value.Float64()
	case float64:
		return value, nil
	case int:
		return float64(value), nil
	default:
		return 0, fmt.Errorf("value 形状没覆盖：%T", valueOf(row, "value"))
	}
}

// ── ② 独立复核（不读金标：第二来源是 CPython 3.10.12 的实测输出）────────────────

func checkIndependentRepr() {
	// 期望值来自真解释器实测（`_scratch/round_p3_7/probe_ref_float.py` 把整批打了出来）
	// —— **不是**从 Go 实现的输出抄下来的（那样这条复核就是同义反复）。
	table := []struct {
		literal string
		want    string
		why     string
	}{
		{"1e15", "1000000000000000.0", "阈值内侧（decpt=16）"},
		{"1e16", "1e+16", "阈值外侧（decpt=17）"},
		{"1.2e16", "1.2e+16", "指数档尾数"},
		{"0.0001", "0.0001", "小数侧阈值内侧（decpt=-3）"},
		{"1e-5", "1e-05", "小数侧阈值外侧（decpt=-4）+ 指数补零到两位"},
		{"2.5e-10", "2.5e-10", "两位指数补零"},
		{"1e100", "1e+100", "三位指数不补零"},
		{"-0.0", "-0.0", "负零的符号位"},
		{"0.0", "0.0", "正零"},
		{"2.0", "2.0", "整数取值的 float 必须带 .0"},
		{"1000.0", "1000.0", "整数取值 + 补零"},
		{"0.5", "0.5", "decpt=0 档（不能写成 .5）"},
		{"1700000000.5", "1700000000.5", "D35 ① 的原例（纪元量级）"},
		{"1.7976931348623157e+308", "1.7976931348623157e+308", "float64 最大值"},
		{"5e-324", "5e-324", "最小非规格化值"},
		{"0.1", "0.1", "最短表示（不是 0.10000000000000001）"},
		{"0.30000000000000004", "0.30000000000000004", "0.1+0.2 那条路"},
	}
	bad := []string{}
	for _, row := range table {
		value, err := strconv.ParseFloat(row.literal, 64)
		if err != nil {
			bad = append(bad, row.literal+"(解析失败)")
			continue
		}
		if got := pyjson.FormatFloat(value); got != row.want {
			bad = append(bad, fmt.Sprintf("%s：Go=%s Python=%s", row.literal, got, row.want))
		}
	}
	check("②.1 独立期望表 17/17（第二来源 = CPython 实测，不读金标）", len(bad) == 0,
		strings.Join(bad, "、"))

	// 阈值判据的另一端：Go 'g' 档的老行为（阈值 6）会把这几个写成指数形式 —— 行为级对照。
	check("②.2 大数阈值 = 16 而不是 Go 'g' 档的 6（1100000.0 必须写成 1100000.0）",
		pyjson.FormatFloat(1100000) == "1100000.0",
		"FormatFloat(1100000) = "+pyjson.FormatFloat(1100000))
	check("②.3 小数阈值 = -4（0.0001 定点、0.00001 指数）",
		pyjson.FormatFloat(0.0001) == "0.0001" && pyjson.FormatFloat(0.00001) == "1e-05",
		"0.0001→"+pyjson.FormatFloat(0.0001)+"，0.00001→"+pyjson.FormatFloat(0.00001))

	// 非有限值是 `json.dumps` 的字面量（**不是** repr 的小写 nan/inf）。
	check("②.4 非有限值 = json.dumps 的 NaN / Infinity / -Infinity",
		pyjson.FormatFloat(math.NaN()) == "NaN" &&
			pyjson.FormatFloat(math.Inf(1)) == "Infinity" &&
			pyjson.FormatFloat(math.Inf(-1)) == "-Infinity",
		pyjson.FormatFloat(math.NaN())+" / "+pyjson.FormatFloat(math.Inf(1))+" / "+
			pyjson.FormatFloat(math.Inf(-1)))
}

// ── ③ 真路径（浮点嵌进对象 / 缩进 / json.Number 那一档）────────────────────────

func checkRealPaths() {
	spaced, err := pyjson.Serialize(pyjson.NewObjectFrom(
		pyjson.F("ts", 1700000000.5), pyjson.F("ratio", 1.0)))
	check(`③.1 Serialize 的对象里浮点逐字节（{"ts": 1700000000.5, "ratio": 1.0}）`,
		err == nil && spaced == `{"ts": 1700000000.5, "ratio": 1.0}`, errText(err, spaced))

	compact, err := pyjson.SerializeCompact(pyjson.NewObjectFrom(pyjson.F("ts", 1e16)))
	check(`③.2 SerializeCompact 用 (",", ":") 分隔符`, err == nil && compact == `{"ts":1e+16}`,
		errText(err, compact))

	indented, err := pyjson.Indent(pyjson.NewObjectFrom(pyjson.F("ts", 1700000000.5)), "  ")
	check("③.3 Indent（落盘登记表那条路）里的浮点与 Serialize 同一份文本",
		err == nil && indented == "{\n  \"ts\": 1700000000.5\n}", errText(err, indented))

	// 非有限值：`json.dumps` 的默认 `allow_nan=True` **不报错**（`NaN` / `Infinity`）。
	nan, err := pyjson.Serialize(math.NaN())
	inf, err2 := pyjson.Serialize(math.Inf(-1))
	check("③.4 非有限值在 Serialize 里不报错（= json.dumps 的默认 allow_nan=True）",
		err == nil && err2 == nil && nan == "NaN" && inf == "-Infinity",
		fmt.Sprint(err, err2, nan, inf))

	// `json.Number` 那一档**不许**被折进浮点格式化（第 158 条同族）。
	number, err := pyjson.Serialize(json.Number("1e16"))
	integer, err2 := pyjson.Serialize(json.Number("9007199254740993"))
	check("③.5 json.Number 走原字面量（1e16 不变成 1e+16、2^53+1 不丢精度）",
		err == nil && err2 == nil && number == "1e16" && integer == "9007199254740993",
		fmt.Sprint(err, err2, number, integer))
}

// ── ④ 零机器面（本层没有可挂闸门的原语 ⇒ 不新增闸门）─────────────────────────

// machineFreeImports 与 `internal/pyjson/assembly_test.go` 里那份白名单**同一份清单**
// （真机上再核一遍：源码守卫是**全树级**的，只跑 scoped 的轨道看不见它 —— 第 194 条）。
var machineFreeImports = map[string]bool{
	"bytes": true, "encoding/json": true, "fmt": true, "io": true, "math": true,
	"math/big": true, "reflect": true, "sort": true, "strconv": true, "strings": true,
}

func checkNoMachineFace(root string) {
	dir := filepath.Join(root, "src", "internal", "pyjson")
	entries, err := os.ReadDir(dir)
	if err != nil {
		check("④.1 读 internal/pyjson 源码目录", false, mask(err.Error()))
		return
	}
	fset := token.NewFileSet()
	extra := map[string]string{}
	files := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files++
		parsed, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ImportsOnly)
		if err != nil {
			check("④.1 解析 "+name, false, mask(err.Error()))
			return
		}
		for _, spec := range parsed.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				check("④.1 读 "+name+" 的 import 字面量", false, mask(err.Error()))
				return
			}
			if !machineFreeImports[imported] {
				extra[imported] = name
			}
		}
	}
	check("④.1 生产源码只 import 白名单里的包（零机器面，扫了 "+
		strconv.Itoa(files)+" 个文件）", files > 0 && len(extra) == 0, fmt.Sprint(extra))

	raw, err := os.ReadFile(filepath.Join(dir, "pyjson.go"))
	if err != nil {
		check("④.2 读 pyjson.go", false, mask(err.Error()))
		return
	}
	check("④.2 本包不出现闸门家族环境变量名（没有原语可挂的闸门不许造）",
		!strings.Contains(string(raw), "DEPLOYFIX_") && !strings.Contains(string(raw), "Getenv"), "")
	fmt.Println("WARN  ④.3 本层没有任何原语（不出网 / 不起子进程 / 不写盘 / 不读时钟）" +
		"⇒ 本轮不新增闸门（go-lessons.md 第 176 / 193 条）；")
	fmt.Println("WARN       这不是「漏了挂闸门」：先数原语、再定闸门数 —— 本层原语数为 0。")
	fmt.Println("WARN  ④.4 本程序自身只读仓库里的两份金标与源码文本：零出网 / 零子进程 / 零写盘。")
}

// ── ⑤ 掩码自查 ────────────────────────────────────────────────────────────────

func checkGoldenIsMachineFree(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("⑤.1 读 expected.json", false, mask(err.Error()))
		return
	}
	text := string(raw)
	leaked := []string{}
	for _, needle := range maskList {
		if needle != "" && len(needle) >= 3 && strings.Contains(text, needle) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(needle))+" 字符>")
		}
	}
	check("⑤.1 已提交金标里没有这台机器的 home / 用户名 / 主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))

	casesRaw, err := os.ReadFile(filepath.Join(goldenDir, "cases.json"))
	if err != nil {
		check("⑤.2 读 cases.json", false, mask(err.Error()))
		return
	}
	paths := []string{}
	for _, needle := range []string{"/home/", "/Users/", `C:\`, `\\wsl`} {
		if strings.Contains(string(casesRaw), needle) {
			paths = append(paths, needle)
		}
	}
	check("⑤.2 用例表是纯字面量（没有机器路径 —— 本域不做 <REAL_HOME> 替换）",
		len(paths) == 0, strings.Join(paths, "、"))
}

// ── 小工具 ─────────────────────────────────────────────────────────────────────

// loadObject 读 JSON（读不到就**当场 exit** —— 别让它伪装成"这一项通过"）。
// 用**生产解码器**（`pyjson.DecodeObject`）：数字因此是 `json.Number`，与 Go 侧金标测试同一形状。
func loadObject(path string) *pyjson.Object {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", mask(err.Error()))
		os.Exit(1)
	}
	obj, err := pyjson.DecodeObject(raw)
	if err != nil {
		fmt.Println("FAIL  解析金标:", mask(err.Error()))
		os.Exit(1)
	}
	return obj
}

func valueOf(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

func objectOf(value any) *pyjson.Object {
	obj, _ := value.(*pyjson.Object)
	return obj
}

func arrayOf(value any) []any {
	items, _ := value.([]any)
	return items
}

func stringOf(obj *pyjson.Object, key string) string {
	text, _ := valueOf(obj, key).(string)
	return text
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func errText(err error, got string) string {
	if err != nil {
		return err.Error()
	}
	return got
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
