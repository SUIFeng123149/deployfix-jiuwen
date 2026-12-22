package pyjson

import (
	"encoding/json"
	"math"
	"strconv"
	"testing"
)

// 金标层的地基：规范化文本必须"值等价即文本相同"，否则 Go/Python 的对账会误报。
func TestCanonicalString(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"nil", nil, "null"},
		{"true", true, "true"},
		{"empty_object", NewObject(), "{}"},
		{"empty_array", []any{}, "[]"},
		{"keys_sorted", NewObjectFrom(F("b", 1), F("a", 2)), `{"a":2,"b":1}`},
		{"chinese_raw", "中文 ⚠️", `"中文 ⚠️"`},
		{"html_not_escaped", "a<b>&c", `"a<b>&c"`},
		{"u2028_raw", "x\u2028y", "\"x\u2028y\""},
		{"quote_and_backslash", `a"b\c`, `"a\"b\\c"`},
		{"control_escapes", "a\tb\nc\rd\x00e", `"a\tb\nc\rd\u0000e"`},
		{"big_int_kept", json.Number("9007199254740993"), "9007199254740993"},
		{"negative_zero_int", json.Number("-0"), "0"},
		{"float_literal_normalized", json.Number("1e3"), "1000"},
		{"float_17g", json.Number("0.1"), "0.10000000000000001"},
		{"nested", NewObjectFrom(F("a", []any{json.Number("1"), NewObjectFrom(F("b", nil))})),
			`{"a":[1,{"b":null}]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := CanonicalString(c.in); got != c.want {
				t.Errorf("CanonicalString = %s，期望 %s", got, c.want)
			}
		})
	}
}

// 序列化必须与 Python `json.dumps(..., ensure_ascii=False, separators=(", ", ": "))` 一致。
func TestSerializePythonStyle(t *testing.T) {
	obj := NewObjectFrom(F("jsonrpc", "2.0"), F("id", json.Number("1")), F("result", NewObjectFrom(F("中文", "v"))))
	got, err := Serialize(obj)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"jsonrpc": "2.0", "id": 1, "result": {"中文": "v"}}`
	if got != want {
		t.Errorf("Serialize = %s，期望 %s", got, want)
	}
}

func TestFormatFloatPythonStyle(t *testing.T) {
	cases := map[float64]string{1: "1.0", -0.5: "-0.5", 1000: "1000.0", 0.5: "0.5"}
	for in, want := range cases {
		if got := FormatFloat(in); got != want {
			t.Errorf("FormatFloat(%v) = %s，期望 %s", in, got, want)
		}
	}
}

// FormatFloat 必须与 Python `json.dumps` 的浮点分支**逐字节一致**（表驱动）。
//
// 这张表的**期望值取自金标域 `pyjson` 的用例**（`regen.py` 跑真 `json.dumps` 得到的
// `repr`，生成脚本 `_scratch/round_p3_7/gen_float_table.py`）—— **不是**照抄 Go 实现的输出。
// 表里同时钉住四条判据：阈值两侧（`1e15`/`1e16`、`0.0001`/`1e-5`）、指数写法（`e+16` / `e-05` /
// `e+308`）、整数取值补 `.0`、`-0.0` 与非规格化极小/极大值。
func TestFormatFloatMatchesPythonRepr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"1e14", "100000000000000.0"},
		{"1e15", "1000000000000000.0"},
		{"1000000000000001.0", "1000000000000001.0"},
		{"9999999999999998.0", "9999999999999998.0"},
		{"1e16", "1e+16"},
		{"1.2e16", "1.2e+16"},
		{"1.5e16", "1.5e+16"},
		{"1e17", "1e+17"},
		{"1e20", "1e+20"},
		{"1e23", "1e+23"},
		{"9.999999999999999e22", "1e+23"},
		{"1700000000.5", "1700000000.5"},
		{"1700000000.25", "1700000000.25"},
		{"1e100", "1e+100"},
		{"1.7976931348623157e+308", "1.7976931348623157e+308"},
		{"-1.7976931348623157e+308", "-1.7976931348623157e+308"},
		{"0.001", "0.001"},
		{"0.0001", "0.0001"},
		{"0.00015", "0.00015"},
		{"1e-5", "1e-05"},
		{"1.5e-5", "1.5e-05"},
		{"1e-6", "1e-06"},
		{"2.5e-10", "2.5e-10"},
		{"5e-324", "5e-324"},
		{"-5e-324", "-5e-324"},
		{"1e-323", "1e-323"},
		{"2.2250738585072014e-308", "2.2250738585072014e-308"},
		{"2.2250738585072011e-308", "2.225073858507201e-308"},
		{"0.0", "0.0"},
		{"-0.0", "-0.0"},
		{"1.0", "1.0"},
		{"2.0", "2.0"},
		{"-2.0", "-2.0"},
		{"-1.5", "-1.5"},
		{"0.5", "0.5"},
		{"-0.5", "-0.5"},
		{"1000.0", "1000.0"},
		{"42.0", "42.0"},
		{"99999.5", "99999.5"},
		{"1234.5", "1234.5"},
		{"0.1", "0.1"},
		{"0.2", "0.2"},
		{"0.3", "0.3"},
		{"0.30000000000000004", "0.30000000000000004"},
		{"1.0000000000000002", "1.0000000000000002"},
		{"9007199254740993.0", "9007199254740992.0"},
		{"-3.25", "-3.25"},
		{"0.01", "0.01"},
	}
	for _, c := range cases {
		value, err := strconv.ParseFloat(c.in, 64)
		if err != nil {
			t.Fatalf("用例字面量 %q 解析失败：%v", c.in, err)
		}
		if got := FormatFloat(value); got != c.want {
			t.Errorf("FormatFloat(%s) = %s，期望 %s（Python repr）", c.in, got, c.want)
		}
		// 用户可见字节走的是 `Serialize`（HTTP 响应体 / 落盘 JSON）⇒ 那条路一起钉。
		text, err := Serialize(value)
		if err != nil {
			t.Fatalf("Serialize(%s) 报错：%v", c.in, err)
		}
		if text != c.want {
			t.Errorf("Serialize(%s) = %s，期望 %s", c.in, text, c.want)
		}
	}
}

// `decpt` 的两端就是"Go 的 'g' 档阈值 6"与"Python repr 的 16"之间的那一跳
// （`go-lessons.md` 第 196 条 = `DECISIONS.md` D35 ①）。
// 这一条把**判据本身**（不是它的某个输出）钉在名字上：改回 6 会在这里和上面那张表同时红。
func TestReprThresholdsMatchCPython(t *testing.T) {
	if reprDecptMax != 16 || reprDecptMin != -4 {
		t.Errorf("CPython `format_float_short` 的 'r' 档判据是 decpt <= -4 || decpt > 16，"+
			"现在是 decpt <= %d || decpt > %d（改它 = 改契约，见 go-lessons 第 196 条）",
			reprDecptMin, reprDecptMax)
	}
}

// 非有限值：`json.dumps` 写 `NaN` / `Infinity` / `-Infinity`（`allow_nan=True` 的默认），
// **不是** `repr()` 的小写 `nan` / `inf` —— 这两层契约不同（`regen.py` 的用例只冻前一层，
// 因为 `Serialize` / `Indent` 等价的是 `json.dumps`）。
func TestFormatFloatNonFiniteUsesJSONLiterals(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{math.NaN(), "NaN"},
		{math.Inf(1), "Infinity"},
		{math.Inf(-1), "-Infinity"},
	}
	for _, c := range cases {
		if got := FormatFloat(c.in); got != c.want {
			t.Errorf("FormatFloat(%v) = %s，期望 %s（json.dumps 的字面量）", c.in, got, c.want)
		}
		text, err := Serialize(c.in)
		if err != nil {
			t.Fatalf("Serialize(%v) 不该报错（json.dumps 默认 allow_nan=True）：%v", c.in, err)
		}
		if text != c.want {
			t.Errorf("Serialize(%v) = %s，期望 %s", c.in, text, c.want)
		}
		// 嵌进对象后同一条路（帧 payload / 响应体就是这么出去的）。
		objText, err := Serialize(NewObjectFrom(F("v", c.in)))
		if err != nil {
			t.Fatalf("Serialize(对象) 报错：%v", err)
		}
		if want := `{"v": ` + c.want + `}`; objText != want {
			t.Errorf("Serialize({\"v\": %v}) = %s，期望 %s", c.in, objText, want)
		}
	}
	// `-0.0` 的符号位（写成 `0` / `0.0` 都是错的）：`math.Signbit` 是唯一判据。
	if got := FormatFloat(math.Copysign(0, -1)); got != "-0.0" {
		t.Errorf("FormatFloat(-0.0) = %s，期望 -0.0", got)
	}
}

// `FormatRepr` 是 P3 第九块新增的导出助手：服务的是 `repr(float)` / `str(float)` 那一层
// （6 处调用点收敛到它，见 `go-lessons.md` 第 198 条 = D36 的待收敛清单）。
//
// 判据两条，实测数据在 `_scratch/round_p3_9/float_tables.log`（A 表）：
//  1. **有限值**与 `FormatFloat` 逐字节相同（Python 3 起 `str(float)` 就是 `repr(float)`）
//     —— 这一条同时保证"有限值那条路只有一份实现"（不是抄一遍，是复用 `formatFiniteFloat`）；
//  2. **非有限值**走小写 `nan` / `inf` / `-inf`（`FormatFloat` 走 `json.dumps` 的大写字面量）。
//
// 两张表都**不是**手抄：期望值来自真解释器（`gen_float_tables.py`）。
func TestFormatReprUsesPythonReprSemantics(t *testing.T) {
	finite := []struct {
		in   string
		want string
	}{
		{"1e15", "1000000000000000.0"},
		{"1e16", "1e+16"},
		{"0.0001", "0.0001"},
		{"1e-5", "1e-05"},
		{"1700000000.5", "1700000000.5"},
		{"5e-324", "5e-324"},
		{"2.0", "2.0"},
		{"-0.0", "-0.0"},
	}
	for _, c := range finite {
		value, err := strconv.ParseFloat(c.in, 64)
		if err != nil {
			t.Fatalf("用例字面量 %q 解析失败：%v", c.in, err)
		}
		if got := FormatRepr(value); got != c.want {
			t.Errorf("FormatRepr(%s) = %q，期望 %q（Python repr/str）", c.in, got, c.want)
		}
		// 有限值两层**必须**逐字节相同（判据只有一份实现；分叉 = 又造出第二份）。
		if FormatRepr(value) != FormatFloat(value) {
			t.Errorf("FormatRepr(%s) = %q，而 FormatFloat 是 %q —— 有限值这一档不许分叉",
				c.in, FormatRepr(value), FormatFloat(value))
		}
	}
	for _, c := range []struct {
		in   float64
		want string
		json string
	}{
		{math.NaN(), "nan", "NaN"},
		{math.Inf(1), "inf", "Infinity"},
		{math.Inf(-1), "-inf", "-Infinity"},
	} {
		if got := FormatRepr(c.in); got != c.want {
			t.Errorf("FormatRepr(%v) = %q，期望 %q（repr/str 的小写）", c.in, got, c.want)
		}
		if got := FormatFloat(c.in); got != c.json {
			t.Errorf("FormatFloat(%v) = %q，期望 %q（json.dumps 的字面量）—— 两层不许合并", c.in, got, c.json)
		}
	}
}

// `json.Number` 那一档**不许**被折进浮点格式化（`go-lessons.md` 第 158 条：
// "漏一档 = 静默失效" —— 同族已 7 次复现）。
//
// `Decode` 出来的数字全是 `json.Number`：它的契约是**原字面量**（整数不丢精度、
// `1e16` 不许被改写成 `1e+16`）。浮点格式化只对真正的 `float64` 生效。
func TestNumberLiteralTierIsNotFoldedIntoFloat(t *testing.T) {
	cases := []struct{ literal, want string }{
		{"1e16", "1e16"},                         // 原字面量，**不是** Python repr 的 1e+16
		{"1700000000.5", "1700000000.5"},         // 与 float64 那条路在这里恰好同形
		{"9007199254740993", "9007199254740993"}, // 2^53+1：整数精度不许丢
		{"-0", "-0"},                             // 整数档的字面量原样（CanonicalString 才归一到 0）
		{"2", "2"},                               // JSON 整数不许被写成 2.0
	}
	for _, c := range cases {
		text, err := Serialize(json.Number(c.literal))
		if err != nil {
			t.Fatalf("Serialize(json.Number(%q)) 报错：%v", c.literal, err)
		}
		if text != c.want {
			t.Errorf("Serialize(json.Number(%q)) = %s，期望 %s（原字面量）", c.literal, text, c.want)
		}
	}
	// `Decode` → `Serialize` 的往返：整数位一个都不许动。
	value, err := Decode([]byte(`{"ts": 1700000000123, "ratio": 1700000000.5}`))
	if err != nil {
		t.Fatalf("Decode 失败：%v", err)
	}
	text, err := Serialize(value)
	if err != nil {
		t.Fatalf("Serialize 失败：%v", err)
	}
	if want := `{"ts": 1700000000123, "ratio": 1700000000.5}`; text != want {
		t.Errorf("往返 = %s，期望 %s", text, want)
	}
}

// 保序解析：键顺序按原始输入，重复键保留首次位置、取最后值（与 Python dict 一致）。
func TestDecodeKeepsOrder(t *testing.T) {
	obj, err := DecodeObject([]byte(`{"z": 1, "a": 2, "z": 3}`))
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, f := range obj.Fields() {
		got += f.Key + "="
	}
	if got != "z=a=" {
		t.Errorf("键序 = %q，期望 %q（重复键取首次位置）", got, "z=a=")
	}
	if v, _ := obj.Get("z"); v.(json.Number).String() != "3" {
		t.Errorf("重复键应取最后值 3，拿到 %v", v)
	}
}

func TestDecodeRejectsTrailingGarbage(t *testing.T) {
	if _, err := Decode([]byte(`{"a": 1} x`)); err == nil {
		t.Error("尾随垃圾应当报错（与 Python json.loads 一致）")
	}
}
