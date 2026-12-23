package pyyaml

import (
	"testing"

	"deployfix/src/internal/pyjson"
)

// shapeJSON 把一次解析结果折成形状树的 JSON 文本（单测里逐字节比，**紧凑分隔符**）。
func shapeJSON(t *testing.T, text string) string {
	t.Helper()
	value, err := SafeLoad(text)
	if err != nil {
		t.Fatalf("SafeLoad(%q) 报错：%v", text, err)
	}
	out, err := pyjson.SerializeCompact(ShapeOf(value))
	if err != nil {
		t.Fatalf("序列化形状失败：%v", err)
	}
	return out
}

// TestSafeLoadFollowsPyYAMLImplicitTyping 钉住**隐式类型解析**（PyYAML 的 YAML 1.1 口径，
// 与 yaml.v3 自己的 YAML 1.2 结论**故意不同**：`yes`/`no`/`on`/`off` 是布尔、`1e3` 是字符串、
// `1:30` 是 90、`0o17` 是字符串、`017` 是 15）。
func TestSafeLoadFollowsPyYAMLImplicitTyping(t *testing.T) {
	cases := map[string]string{
		"yes":                     `["bool","true"]`,
		"no":                      `["bool","false"]`,
		"on":                      `["bool","true"]`,
		"off":                     `["bool","false"]`,
		"True":                    `["bool","true"]`,
		"yEs":                     `["str","yEs"]`, // 大小写敏感：PyYAML 的布尔表里没有它
		"y":                       `["str","y"]`,
		"~":                       `["none"]`,
		"null":                    `["none"]`,
		"NULL":                    `["none"]`,
		"":                        `["none"]`,
		"0":                       `["int","0"]`,
		"017":                     `["int","15"]`,
		"0o17":                    `["str","0o17"]`, // PyYAML 的八进制写法是 `017`，不是 `0o17`
		"0x1f":                    `["int","31"]`,
		"0b101":                   `["int","5"]`,
		"1_000":                   `["int","1000"]`,
		"1:30":                    `["int","90"]`,
		"+1":                      `["int","1"]`,
		"-7":                      `["int","-7"]`,
		"1e3":                     `["str","1e3"]`, // PyYAML 的指数**必须带符号**、而且必须有小圆点
		"1E+3":                    `["str","1E+3"]`,
		"1.0E+3":                  `["float","1000.0"]`,
		"1.0":                     `["float","1.0"]`,
		".5":                      `["float","0.5"]`,
		"1.":                      `["float","1.0"]`,
		"1:30.5":                  `["float","90.5"]`,
		".inf":                    `["float","inf"]`,
		"-.INF":                   `["float","-inf"]`,
		"hello":                   `["str","hello"]`,
		"12345678901234567890123": `["int","12345678901234567890123"]`, // 任意精度
	}
	for text, want := range cases {
		// 标量要包在映射里才是"裸标量"（顶层裸标量同样是标量，两条都测）
		if got := shapeJSON(t, text); got != want {
			t.Errorf("裸标量 %q 的形状：got %s want %s", text, got, want)
		}
		if got := shapeJSON(t, "k: "+text); got != `["dict",["k",`+want+`]]` {
			t.Errorf("映射值 %q 的形状：got %s", text, got)
		}
	}
}

// TestSafeLoadQuotingAndTags 钉住"引号/块标量一律字符串"与"显式标签按标签构造"。
func TestSafeLoadQuotingAndTags(t *testing.T) {
	cases := map[string]string{
		`"yes"`:            `["str","yes"]`,
		`'yes'`:            `["str","yes"]`,
		`"1"`:              `["str","1"]`,
		`"null"`:           `["str","null"]`,
		`!!str yes`:        `["str","yes"]`,
		`!!str 123`:        `["str","123"]`,
		`!!int "7"`:        `["int","7"]`,
		`!!float "2"`:      `["float","2.0"]`,
		`!!bool "no"`:      `["bool","false"]`,
		`!!null "x"`:       `["none"]`,
		"k: |\n  a\n  b\n": `["dict",["k",["str","a\nb\n"]]]`,
		"k: >\n  a\n  b\n": `["dict",["k",["str","a b\n"]]]`,
	}
	for text, want := range cases {
		if got := shapeJSON(t, text); got != want {
			t.Errorf("%q 的形状：got %s want %s", text, got, want)
		}
	}
}

// TestSafeLoadStructureAndOrder 结构、键序、重复键、锚点/别名、合并键。
//
// **键序是契约**：`derive_health_targets` 按 compose 里服务的声明顺序出健康目标。
func TestSafeLoadStructureAndOrder(t *testing.T) {
	cases := map[string]string{
		"zeta: 1\nalpha: 2\n": `["dict",["zeta",["int","1"]],["alpha",["int","2"]]]`,
		"a: 1\na: 2\nb: 3\n":  `["dict",["a",["int","2"]],["b",["int","3"]]]`, // 后来者覆盖、位置取首次
		"a: [1, two, 3.5]\n":  `["dict",["a",["list",["int","1"],["str","two"],["float","3.5"]]]]`,
		"a:\n  b: c\n":        `["dict",["a",["dict",["b",["str","c"]]]]]`,
		"- x\n- y\n":          `["list",["str","x"],["str","y"]]`,
		"base: &b\n  x: 1\nchild:\n  <<: *b\n  y: 2\n": `["dict",["base",["dict",["x",["int","1"]]]],["child",["dict",["x",["int","1"]],["y",["int","2"]]]]]`,
		"one: &a\n  x: 1\ntwo: *a\n":                   `["dict",["one",["dict",["x",["int","1"]]]],["two",["dict",["x",["int","1"]]]]]`,
		// 合并键列表：PyYAML 先 `submerge.reverse()`，所以**列表里靠前的映射优先**
		// （参考实现实测：`[*a, *b]` 里 a 的 v 赢、`[*b, *a]` 里 b 的 v 赢）
		"a: &a\n  v: 1\nb: &b\n  v: 2\nc:\n  <<: [*a, *b]\n": `["dict",["a",["dict",["v",["int","1"]]]],["b",["dict",["v",["int","2"]]]],["c",["dict",["v",["int","1"]]]]]`,
		// 自己的键覆盖合并来的（值取自己、位置取合并那一次）
		"a: &a\n  v: 1\nb:\n  <<: *a\n  v: 9\n": `["dict",["a",["dict",["v",["int","1"]]]],["b",["dict",["v",["int","9"]]]]]`,
		// 非字符串键按 str(key) 折（金标 regen 的 jsonable 同口径）
		"1: a\ntrue: b\n": `["dict",["1",["str","a"]],["True",["str","b"]]]`,
	}
	for text, want := range cases {
		if got := shapeJSON(t, text); got != want {
			t.Errorf("%q 的形状：\n  got  %s\n  want %s", text, got, want)
		}
	}
}

// TestSafeLoadErrors 与 PyYAML 同口径的几条失败路径。
func TestSafeLoadErrors(t *testing.T) {
	cases := []string{
		"a: b\n---\nc: d\n",   // 多文档：safe_load 只接受单文档
		"<<\n",                // 顶层裸 `<<`：merge 标签没有构造器
		"a: <<\n",             // 值位置的 merge 标签没有构造器
		"a: =\n",              // 值位置的 value 标签没有构造器
		"a: !custom 1\n",      // 未知标签
		"a: !!set {x: 1}\n",   // PyYAML 构造 set（Go 侧明确报错，见包注释）
		"a: !!omap\n- x: 1\n", // PyYAML 构造元组列表（同上）
		"a: b: c\n",           // 语法错误
		"\ta: 1\n",            // 制表符缩进
		"[1, 2]: x\n",         // 不可哈希的键
	}
	for _, text := range cases {
		if _, err := SafeLoad(text); err == nil {
			t.Errorf("%q 应当报错", text)
		}
	}
}

// TestSafeLoadEmptyAndSingleDoc 空输入与"只有分隔符"的文档都回 None（PyYAML 口径）。
func TestSafeLoadEmptyAndSingleDoc(t *testing.T) {
	for _, text := range []string{"", "---\n", "# 只有注释\n"} {
		value, err := SafeLoad(text)
		if err != nil {
			t.Fatalf("%q 不该报错：%v", text, err)
		}
		if value != nil {
			t.Errorf("%q 应当是 None，实际 %#v", text, value)
		}
	}
}

// TestPyFloatStrFollowsCPython 钉住 CPython `str(float)` 的定点/科学计数切换阈值。
func TestPyFloatStrFollowsCPython(t *testing.T) {
	// `0.1 + 0.2` 必须**运行时**算：Go 的常量算术是精确的（`0.1 + 0.2` 常量 == 0.3），
	// 而 CPython 与 Go 的 float64 运行时加法都给 0.30000000000000004（`%g` 会给 0.3）。
	sum := 0.1
	sum += 0.2
	cases := map[float64]string{
		0:                  "0.0",
		1:                  "1.0",
		-1.5:               "-1.5",
		0.5:                "0.5",
		1e15:               "1000000000000000.0",
		1e16:               "1e+16",
		1.5e16:             "1.5e+16",
		1e-4:               "0.0001",
		1e-5:               "1e-05",
		1234567890123456.0: "1234567890123456.0",
		sum:                "0.30000000000000004",
	}
	for value, want := range cases {
		if got := PyFloatStr(value); got != want {
			t.Errorf("PyFloatStr(%v)：got %q want %q", value, got, want)
		}
	}
}
