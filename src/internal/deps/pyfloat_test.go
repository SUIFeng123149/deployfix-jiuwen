package deps

// P3 第九块 · **判据守卫**（`go-lessons.md` 第 198 条 = `DECISIONS.md` D36 的待收敛清单）。
//
// 这一条与同批另外 6 条**形态不同**，因为这一处的判据**本来就不同**：
// `internal/deps` 落盘的 `deployfix-deps.yml` 走的是 PyYAML `safe_dump`，而 PyYAML 的
// `represent_float` 不是"把 repr 原样写出去"，它在 repr 之上还有两步（源码逐字照抄）：
//
//	value = repr(data).lower()
//	if '.' not in value and 'e' in value:
//	    value = value.replace('e', '.0e', 1)
//
// ⇒ `1e16` 落盘成 `1.0e+16`（**不是** `pyjson.FormatRepr` 的 `1e+16`），非有限值走
// `.nan` / `.inf` / `-.inf`（**不是** `json.dumps` 的 `NaN` / `Infinity`）。
// 所以这一条**不许**断言"== pyjson.FormatRepr"：那是判据降级（`go-lessons.md` 第 196 条的
// 同族错误反过来犯）。它断言的是**真 PyYAML 的字节**。
//
// repr 那一段仍然收敛到共享原语 `pyjson.FormatRepr`（只此一份实现）；
// PyYAML 自己的两步留在 `pyYAMLFloat` 里、就地登记理由。
//
// 期望值来自真 PyYAML 6.0.3（生成脚本 `_scratch/round_p3_9/gen_float_tables.py`，
// `float_tables.log` 的 C 表 = 标量、D 表 = **端到端** `safe_dump({"v": x}, allow_unicode=True,
// sort_keys=False)`）。两条都断言：标量面钉住判据本身，端到端面钉住"这个标量真的以这个形状
// 出去"（引号 / flow / 折行都由 emitter 决定，光测标量函数看不见）。
//
// 为什么非补不可：既有 `deps` 金标**一条浮点都没有**（实测：compose 模板里没有浮点标量）
// ⇒ 这个分支此前是"没人看过的活代码"，`1e16` 这条路的三个错（缺 `.0e`、阈值 6、非有限值大小写）
// 全都测不到。

import (
	"math"
	"strconv"
	"testing"

	"deployfix/src/internal/pyjson"
)

type yamlFloatCase struct {
	in   string
	want string // `represent_float` 的标量文本
	doc  string // `safe_dump({"v": x}, allow_unicode=True, sort_keys=False)` 的整份产物
}

var yamlFloatCases = []yamlFloatCase{
	{"1e15", "1000000000000000.0", "v: 1000000000000000.0\n"},
	{"1e16", "1.0e+16", "v: 1.0e+16\n"},
	{"1e17", "1.0e+17", "v: 1.0e+17\n"},
	{"1e308", "1.0e+308", "v: 1.0e+308\n"},
	{"-1e308", "-1.0e+308", "v: -1.0e+308\n"},
	{"9999999999999998.0", "9999999999999998.0", "v: 9999999999999998.0\n"},
	{"0.0001", "0.0001", "v: 0.0001\n"},
	{"1e-5", "1.0e-05", "v: 1.0e-05\n"},
	{"1.5e-7", "1.5e-07", "v: 1.5e-07\n"},
	{"5e-324", "5.0e-324", "v: 5.0e-324\n"},
	{"1700000000.5", "1700000000.5", "v: 1700000000.5\n"},
	{"1234.5678", "1234.5678", "v: 1234.5678\n"},
	{"1234567.89", "1234567.89", "v: 1234567.89\n"},
	{"0.30000000000000004", "0.30000000000000004", "v: 0.30000000000000004\n"},
	{"2.0", "2.0", "v: 2.0\n"},
	{"42.0", "42.0", "v: 42.0\n"},
	{"0.5", "0.5", "v: 0.5\n"},
	{"0.0", "0.0", "v: 0.0\n"},
	{"-0.0", "-0.0", "v: -0.0\n"},
}

var yamlFloatNonFinite = []struct {
	in   float64
	want string
	doc  string
}{
	{math.NaN(), ".nan", "v: .nan\n"},
	{math.Inf(1), ".inf", "v: .inf\n"},
	{math.Inf(-1), "-.inf", "v: -.inf\n"},
}

func TestPyYAMLFloatMatchesSafeDump(t *testing.T) {
	for _, c := range yamlFloatCases {
		value, err := strconv.ParseFloat(c.in, 64)
		if err != nil {
			t.Fatalf("用例字面量 %q 解析失败：%v", c.in, err)
		}
		if got := pyYAMLFloat(value); got != c.want {
			t.Errorf("pyYAMLFloat(%s) = %q，期望 %q（PyYAML represent_float）", c.in, got, c.want)
		}
		got := DumpYAML(pyjson.NewObjectFrom(pyjson.F("v", value)))
		if got != c.doc {
			t.Errorf("DumpYAML({v: %s}) = %q，期望 %q（真 PyYAML safe_dump）", c.in, got, c.doc)
		}
	}
	for _, c := range yamlFloatNonFinite {
		if got := pyYAMLFloat(c.in); got != c.want {
			t.Errorf("pyYAMLFloat(%v) = %q，期望 %q（PyYAML 的特值字面量）", c.in, got, c.want)
		}
		got := DumpYAML(pyjson.NewObjectFrom(pyjson.F("v", c.in)))
		if got != c.doc {
			t.Errorf("DumpYAML({v: %v}) = %q，期望 %q（真 PyYAML safe_dump）", c.in, got, c.doc)
		}
	}
}

// TestPyYAMLFloatIsNotTheReprJudgment 把"**这一处与 repr 判据真的不同**"钉成断言。
//
// 反向作用：如果以后有人把 `pyYAMLFloat` 简化成"直接返回 `pyjson.FormatRepr`"（"看着像收敛，
// 其实是判据降级"），下面这些取值会立刻红。反过来，`TestPyYAMLFloatMatchesSafeDump` 保证
// 它也不会被改回 Go `'g'` 档（那是本轮修掉的第二个错）。
func TestPyYAMLFloatIsNotTheReprJudgment(t *testing.T) {
	divergent := 0
	for _, c := range yamlFloatCases {
		value, err := strconv.ParseFloat(c.in, 64)
		if err != nil {
			t.Fatalf("用例字面量 %q 解析失败：%v", c.in, err)
		}
		if pyYAMLFloat(value) != pyjson.FormatRepr(value) {
			divergent++
		}
	}
	if divergent == 0 {
		t.Errorf("PyYAML 的浮点文本与 `repr` 在整张表上一处都不分叉 —— 判据表选错了" +
			"（它必须覆盖 `.0e` 插入与特值字面量）")
	}
	// 点名最典型的三处（失败时一眼看得懂差异在哪一层）。
	for _, c := range []struct{ in, yaml, repr string }{
		{"1e16", "1.0e+16", "1e+16"},
		{"1e-5", "1.0e-05", "1e-05"},
		{"5e-324", "5.0e-324", "5e-324"},
	} {
		value, _ := strconv.ParseFloat(c.in, 64)
		if got := pyYAMLFloat(value); got != c.yaml {
			t.Errorf("pyYAMLFloat(%s) = %q，期望 %q", c.in, got, c.yaml)
		}
		if got := pyjson.FormatRepr(value); got != c.repr {
			t.Errorf("pyjson.FormatRepr(%s) = %q，期望 %q", c.in, got, c.repr)
		}
	}
	if got := pyYAMLFloat(math.NaN()); got != ".nan" {
		t.Errorf("pyYAMLFloat(NaN) = %q，期望 \".nan\"（不是 json.dumps 的 NaN，也不是 repr 的 nan）", got)
	}
}
