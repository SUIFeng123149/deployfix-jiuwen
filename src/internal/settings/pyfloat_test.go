package settings

// P3 第九块 · **跨包一致性守卫**（`go-lessons.md` 第 198 条 = `DECISIONS.md` D36 的待收敛清单）。
//
// 这一条守卫回答的问题：`internal/settings` 里那两处"浮点 → 文本"**有没有再分叉**。
//
// 为什么本包与别的包不一样 —— 同一个 f-string 里就有**两个不同判据**
// （`src/deployfix/settings.py:212/214`）：
//
//	raise SettingsError(f"{item.label}：不能小于 {item.minimum:g}（收到 {number}）")
//	                          ↑ 判据 1：`f"{x:g}"`（precision 6）   ↑ 判据 2：`str(x)`
//
// 判据 1 = `formatG`（**不该**用 `pyjson`：`{:g}` 与 `repr` 在位数/阈值上都不同）；
// 判据 2 = `formatNumber` 的 float 档（**必须**用 `pyjson.FormatRepr`）。
//
// 两张表的期望值都来自真解释器（生成脚本 `_scratch/round_p3_9/gen_float_tables.py`
// → `float_tables.log`），**不是**照抄 Go 实现的输出 —— 否则"两份都错得一样"照样绿。
//
// 覆盖的取值按本轮要求取齐：`1e15` / `1e16`（阈值上侧）、`0.0001` / `1e-5`（阈值下侧）、
// `1700000000.5`（D35 原例）、`-0.0`（符号位）与非有限值三档（小写 / 大写的分界）。

import (
	"math"
	"strconv"
	"testing"

	"deployfix/src/internal/pyjson"
)

// floatJudgmentCase 一行同时钉**两个判据**的期望值（它们的差就是"判据不同"的证据）。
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

// TestFormatNumberFloatIsByteIdenticalToPyJSON 是**收敛守卫**：
// 报错文案里"（收到 xxx）"那一格（float 档）必须**逐字节**等于共享原语 `pyjson.FormatRepr`
// —— 谁把它改回 Go `'g'` 档（阈值 6）或改成 `formatG`（precision 6），这里当场红。
//
// 两重断言，缺一不可：
//
//	① 与**真解释器量出来的字面量**比（独立于 `pyjson`）—— 防"两份都错得一样"（第 198 条）；
//	② 与 `pyjson.FormatRepr` 比（跨包一致性）—— 防"这一处又自己长出一份实现"。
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

// TestFormatGMatchesPythonGFormat `formatG` 是**另一条判据**（`f"{x:g}"`，precision 6）：
// 它的期望值来自真解释器，**不许**被"统一"成 `repr` 口径。
//
// 为什么不能与上面那条合并（判据一个字都不许放宽）：`{:g}` 是**格式化说明符** ——
// 四舍五入到 6 位有效数字、阈值是 6；而 `repr` 是最短往返、阈值是 16。
// 实测分叉（第 196 / 198 条）：`1700000000.5` 两侧是 `1.7e+09` / `1700000000.5`。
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

// TestGFormatAndReprAreDifferentJudgments 把"**这两个判据真的不同**"这句话本身钉成断言。
//
// 反向作用：如果以后有人把 `formatG` 直接改成 `pyjson.FormatRepr`（"看着像收敛，其实是判据降级"），
// 上面那张 `{:g}` 表会红；如果有人反过来把 `formatNumber` 改回 `formatG`，第一条守卫会红。
// 这一条则保证"两者等价"这种改法**不可能**被当成合规 —— 至少在下面这些取值上必须分叉。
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
