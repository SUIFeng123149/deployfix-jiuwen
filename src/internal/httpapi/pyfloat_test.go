package httpapi

import (
	"math"
	"strconv"
	"testing"

	"deployfix/src/internal/pyjson"
)

type floatTextCase struct {
	in   string
	want string
}

var floatTextCases = []floatTextCase{
	{"1e15", "1000000000000000.0"},
	{"1e16", "1e+16"},
	{"1e17", "1e+17"},
	{"1e308", "1e+308"},
	{"-1e308", "-1e+308"},
	{"9999999999999998.0", "9999999999999998.0"},
	{"0.0001", "0.0001"},
	{"1e-5", "1e-05"},
	{"1.5e-7", "1.5e-07"},
	{"5e-324", "5e-324"},
	{"1700000000.5", "1700000000.5"},
	{"1234.5678", "1234.5678"},
	{"1234567.89", "1234567.89"},
	{"0.30000000000000004", "0.30000000000000004"},
	{"2.0", "2.0"},
	{"42.0", "42.0"},
	{"0.5", "0.5"},
	{"0.0", "0.0"},
	{"-0.0", "-0.0"},
}

var floatTextNonFinite = []struct {
	in   float64
	want string
}{
	{math.NaN(), "nan"},
	{math.Inf(1), "inf"},
	{math.Inf(-1), "-inf"},
}

func TestPythonFloatTextIsByteIdenticalToPyJSON(t *testing.T) {
	for _, c := range floatTextCases {
		value, err := strconv.ParseFloat(c.in, 64)
		if err != nil {
			t.Fatalf("用例字面量 %q 解析失败：%v", c.in, err)
		}
		for name, got := range map[string]string{
			"pythonFloatText": pythonFloatText(value),
			"pyStr":           pyStr(value),
		} {
			if got != c.want {
				t.Errorf("%s(%s) = %q，期望 %q（Python str(float)）", name, c.in, got, c.want)
			}
			if want := pyjson.FormatRepr(value); got != want {
				t.Errorf("%s(%s) = %q，与 pyjson.FormatRepr 不一致（= %q）—— 这一处又分叉了",
					name, c.in, got, want)
			}
		}
	}
	for _, c := range floatTextNonFinite {
		for name, got := range map[string]string{
			"pythonFloatText": pythonFloatText(c.in),
			"pyStr":           pyStr(c.in),
		} {
			if got != c.want {
				t.Errorf("%s(%v) = %q，期望 %q（Python str(float) 是小写）", name, c.in, got, c.want)
			}
			if want := pyjson.FormatRepr(c.in); got != want {
				t.Errorf("%s(%v) = %q，与 pyjson.FormatRepr 不一致（= %q）", name, c.in, got, want)
			}
		}
	}
}
