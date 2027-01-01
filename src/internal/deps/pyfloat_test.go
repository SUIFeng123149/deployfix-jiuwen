package deps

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
