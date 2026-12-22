package web

// P3 第九块 · **跨包一致性守卫**（`go-lessons.md` 第 198 条 = `DECISIONS.md` D36 的待收敛清单）。
//
// 守的是什么：`internal/web` 的 `pyTextValue`（= 参考实现的 `str(value)`，用在
// `deploy_mode.normalize` / `deploy_options.parse_port` 的 `str(value).strip()` 那一句）里的
// **float64 档**必须与共享原语 `pyjson.FormatRepr`（Python `str(float)` == `repr(float)`）逐字节一致。
//
// 为什么这条守卫非有不可：改动前这里有**第二份实现** —— Go `'g'` 档 + "无 `.`/`e` 补 `.0`"，
// 阈值是 6（Python 是 16）⇒ `|exp| >= 6` 与 Python 不一致；非有限值还会退化成 `NaN` / `+Inf`
// （Python 是 `nan` / `inf`）。**当时看不出来**，因为它与共享原语"两份都错得一样"。
//
// 两重断言，缺一不可：
//  ① 与**真解释器量出来**的字面量比（表来自 `_scratch/round_p3_9/gen_float_tables.py`
//     → `float_tables.log`，A 表）—— 防"两份都错得一样"；
//  ② 与 `pyjson.FormatRepr` 比（跨包一致性）—— 谁把这一处改回 `'g'` 档，这里当场红。
//
// 取值覆盖本轮要求的每一档：跨阈值大小（`1e15`/`1e16`、`0.0001`/`1e-5`）、`1700000000.5`、
// `-0.0`（符号位）、最短往返（`0.30000000000000004`）、非规格化极值（`5e-324`/`1e308`）与非有限值。

import (
	"encoding/json"
	"math"
	"strconv"
	"testing"

	"deployfix/src/internal/pyjson"
)

type floatTextCase struct {
	in   string
	want string
}

// floatTextCases 是 A 表（Python `repr(float)` / `str(float)`）的逐字节期望值。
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

func TestPyTextValueFloatIsByteIdenticalToPyJSON(t *testing.T) {
	for _, c := range floatTextCases {
		value, err := strconv.ParseFloat(c.in, 64)
		if err != nil {
			t.Fatalf("用例字面量 %q 解析失败：%v", c.in, err)
		}
		got := pyTextValue(value)
		if got != c.want {
			t.Errorf("pyTextValue(%s) = %q，期望 %q（Python str(float)）", c.in, got, c.want)
		}
		if want := pyjson.FormatRepr(value); got != want {
			t.Errorf("pyTextValue(%s) = %q，与 pyjson.FormatRepr 不一致（= %q）—— 这一处又分叉了",
				c.in, got, want)
		}
	}
	for _, c := range floatTextNonFinite {
		got := pyTextValue(c.in)
		if got != c.want {
			t.Errorf("pyTextValue(%v) = %q，期望 %q（Python str(float) 是小写）", c.in, got, c.want)
		}
		if want := pyjson.FormatRepr(c.in); got != want {
			t.Errorf("pyTextValue(%v) = %q，与 pyjson.FormatRepr 不一致（= %q）", c.in, got, want)
		}
	}
	// `json.Number` 那一档**不许**被折进浮点格式化（`go-lessons.md` 第 158 条）：
	// 它的契约是**原字面量**（`1e16` 不许被改写成 `1e+16`）。
	if got := pyTextValue(json.Number("1e16")); got != "1e16" {
		t.Errorf("pyTextValue(json.Number(\"1e16\")) = %q，期望原字面量 \"1e16\"", got)
	}
}
