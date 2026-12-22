package httpapi

// P3 第九块 · **跨包一致性守卫**（`go-lessons.md` 第 198 条 = `DECISIONS.md` D36 的待收敛清单）。
//
// 守的是什么：`internal/httpapi` 的 `pyStr` → `pythonFloatText`（= 参考实现的 `str(value)`，
// HTTP 装配面上"值 → 用户可见文本"的唯一入口，例如 `connections_http.go` 的端口/标签）里的
// **float64 档**必须与共享原语 `pyjson.FormatRepr`（Python `str(float)` == `repr(float)`）逐字节一致。
//
// 改动前这里是**第二份实现**（Go `'g'` 档 + "无 `.`/`e` 补 `.0`"）：阈值 6（Python 16）
// ⇒ `|exp| >= 6` 与 Python 不一致；非有限值退化成 `NaN` / `+Inf`（Python 是 `nan` / `inf`）。
//
// 两重断言：① 与真解释器量出来的字面量比（`_scratch/round_p3_9/gen_float_tables.py` 的 A 表）；
// ② 与 `pyjson.FormatRepr` 比 —— 谁把这一处改回 `'g'` 档，这里当场红。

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
		// 标称调用点（`pyStr` 的 float64 档 → 本函数）两处都钉：谁改坏哪一层都看得见。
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
