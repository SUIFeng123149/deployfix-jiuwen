package settings

import (
	"math"
	"strconv"
	"testing"

	"deployfix/src/internal/pyjson"
)

type floatJudgmentCase struct {
	in   string
	repr string // Python `str(float)` == `repr(float)`
	gfmt string // Python `f"{x:g}"`
}

var floatJudgmentCases = []floatJudgmentCase{
	{"1e15", "1000000000000000.0", "1e+15"},
	{"1e16", "1e+16", "1e+16"},
	{"1e17", "1e+17", "1e+17"},
	{"1e308", "1e+308", "1e+308"},
	{"-1e308", "-1e+308", "-1e+308"},
	{"9999999999999998.0", "9999999999999998.0", "1e+16"},
	{"0.0001", "0.0001", "0.0001"},
	{"1e-5", "1e-05", "1e-05"},
	{"1.5e-7", "1.5e-07", "1.5e-07"},
	{"5e-324", "5e-324", "4.94066e-324"},
	{"1700000000.5", "1700000000.5", "1.7e+09"},
	{"1234.5678", "1234.5678", "1234.57"},
	{"1234567.89", "1234567.89", "1.23457e+06"},
	{"0.30000000000000004", "0.30000000000000004", "0.3"},
	{"2.0", "2.0", "2"},
	{"42.0", "42.0", "42"},
	{"0.5", "0.5", "0.5"},
	{"0.0", "0.0", "0"},
	{"-0.0", "-0.0", "-0"},
}

// nonFiniteJudgmentCases 非有限值：`str(float)` 是小写 `nan`/`inf`/`-inf`；
// `f"{x:g}"` 也是小写（这一档两者恰好同形），而 `json.dumps` 才是大写 `NaN`/`Infinity`。
var nonFiniteJudgmentCases = []struct {
	in   float64
	repr string
	gfmt string
}{
	{math.NaN(), "nan", "nan"},
	{math.Inf(1), "inf", "inf"},
	{math.Inf(-1), "-inf", "-inf"},
}

func parseFloatCase(t *testing.T, literal string) float64 {
	t.Helper()
	value, err := strconv.ParseFloat(literal, 64)
	if err != nil {
		t.Fatalf("用例字面量 %q 解析失败：%v", literal, err)
	}
	return value
}

func TestFormatNumberFloatIsByteIdenticalToPyJSON(t *testing.T) {
	for _, c := range floatJudgmentCases {
		value := parseFloatCase(t, c.in)
		if got := formatNumber("float", value); got != c.repr {
			t.Errorf("formatNumber(\"float\", %s) = %q，期望 %q（Python str(float)）",
				c.in, got, c.repr)
		}
		if got := formatNumber("float", value); got != pyjson.FormatRepr(value) {
			t.Errorf("formatNumber(\"float\", %s) = %q，与 pyjson.FormatRepr 不一致（= %q）—— "+
				"这一处又分叉了", c.in, got, pyjson.FormatRepr(value))
		}
	}
	for _, c := range nonFiniteJudgmentCases {
		if got := formatNumber("float", c.in); got != c.repr {
			t.Errorf("formatNumber(\"float\", %v) = %q，期望 %q（Python str(float)）", c.in, got, c.repr)
		}
		if got := formatNumber("float", c.in); got != pyjson.FormatRepr(c.in) {
			t.Errorf("formatNumber(\"float\", %v) = %q，与 pyjson.FormatRepr 不一致（= %q）",
				c.in, got, pyjson.FormatRepr(c.in))
		}
	}
	// int 档走的是 `{number}` 的整数形（Python `str(int)`）：不许被折进浮点格式化
	// （`go-lessons.md` 第 158 条"漏一档 = 静默失效"）。
	if got := formatNumber("int", 240); got != "240" {
		t.Errorf("formatNumber(\"int\", 240) = %q，期望 \"240\"", got)
	}
}

func TestFormatGMatchesPythonGFormat(t *testing.T) {
	for _, c := range floatJudgmentCases {
		value := parseFloatCase(t, c.in)
		want := c.gfmt
		if got := formatG(value); got != want {
			t.Errorf("formatG(%s) = %q，期望 %q（Python f\"{x:g}\"）", c.in, got, want)
		}
	}
	for _, c := range nonFiniteJudgmentCases {
		if got := formatG(c.in); got != c.gfmt {
			t.Errorf("formatG(%v) = %q，期望 %q（Python f\"{x:g}\"）", c.in, got, c.gfmt)
		}
	}
}

func TestGFormatAndReprAreDifferentJudgments(t *testing.T) {
	divergent := 0
	for _, c := range floatJudgmentCases {
		value := parseFloatCase(t, c.in)
		if formatG(value) != pyjson.FormatRepr(value) {
			divergent++
		}
	}
	if divergent == 0 {
		t.Errorf("`f\"{x:g}\"` 与 `repr` 在整张表上一处都不分叉 —— 判据表选错了" +
			"（它必须覆盖 >6 位有效数字 / |exp| >= 6 的取值）")
	}
	// 点名最典型的一处（`DECISIONS.md` D36 的原例），失败时一眼看得懂。
	if got, want := formatG(1700000000.5), "1.7e+09"; got != want {
		t.Errorf("formatG(1700000000.5) = %q，期望 %q", got, want)
	}
	if got, want := pyjson.FormatRepr(1700000000.5), "1700000000.5"; got != want {
		t.Errorf("FormatRepr(1700000000.5) = %q，期望 %q", got, want)
	}
}
