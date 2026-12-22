package pyyaml_test

import (
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pyyaml"
)

// YAML 解析面（PyYAML `yaml.safe_load` 的语义）金标重放（P2 第十八块）。
//
// 这一层冻的是"文本 → 值"的全部可观察语义：隐式类型解析（bool/null/int/float/timestamp/
// merge/value 七张表）、引号与块标量、显式标签、重复键、锚点/别名、合并键（映射与列表）、
// 多文档、未知标签报错、非字符串键的折法。
//
// **期望值是"形状树"**（类型 + 值 + 键序，见 `pyyaml.ShapeOf`）：`CanonicalString` 会按 key
// 排序、按值归一数字（`1` 与 `1.0` 都成 `1`），于是"类型"与"顺序"两类判据在值级金标里
// 是隐形的（docs §10.4 第 107 条）—— 形状树把它们显式化（`["int","1"]` vs `["float","1.0"]`、
// dict 按声明序展开）。
//
// **本域一次机器都不读**（纯文本 → 值）：`calls` 恒为空，参考侧也没有任何注入面
// （真 PyYAML 就是被测面）；`regen.py` 的 `_assert_restored()` 自检的是"没改过 PyYAML 的表"。
func TestGoldenYAML(t *testing.T) {
	cases, expected, err := golden.Load("yaml")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("yaml")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runYAMLCase(c)
		if diff, overridden := allowed[id]; overridden {
			// 被批准的差异：`go_result: error` 是**断言**（"Go 必须失败"），不是免死金牌。
			if diff.GoResult == "error" && !isErrorResult(got) {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错：%s", id,
					firstChars(diff.Reason, 40), pyjson.CanonicalString(got))
			}
			continue
		}
		if gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want); gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, trim(wantCanon, 700), trim(gotCanon, 700))
		}
	}
	if seen != 41 {
		t.Errorf("金标里共有 41 条用例，实际遍历到 %d 条", seen)
	}
}

// TestYAMLConstants 常量表也是契约：**PyYAML 的七张隐式解析正则 + 布尔拼写表**逐条对账。
//
// 为什么单独一条：正则决定"哪个文本算布尔/整数/时间戳"，改一个字符就会静默换答案，
// 而用例未必覆盖到那一个组合（docs §10.4 第 103 条）。
func TestYAMLConstants(t *testing.T) {
	_, expected, err := golden.Load("yaml")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	want := golden.Obj(golden.Value(expected, "constants"))
	if want == nil {
		t.Fatal("金标里没有 constants")
	}
	got := pyyaml.Constants()
	for _, field := range want.Fields() {
		value, _ := got.Get(field.Key)
		if pyjson.CanonicalString(value) != pyjson.CanonicalString(field.Value) {
			t.Errorf("常量 %s 与参考实现不一致\n  参考: %s\n  Go  : %s", field.Key,
				pyjson.CanonicalString(field.Value), pyjson.CanonicalString(value))
		}
	}
	if len(got.Fields()) != len(want.Fields()) {
		t.Errorf("常量表的键数不一致：got %d want %d", len(got.Fields()), len(want.Fields()))
	}
}

// TestSafeLoadReturnsOrderedObject 顺序类契约：映射必须给**保序对象**（compose 的服务顺序、
// k8s 的多份文档顺序都直接进用户可见的健康目标列表）。
func TestSafeLoadReturnsOrderedObject(t *testing.T) {
	value, err := pyyaml.SafeLoad("zeta: 1\nalpha: 2\nmiddle: 3\n")
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	object, ok := value.(*pyjson.Object)
	if !ok {
		t.Fatalf("顶层映射应当是 *pyjson.Object（保序），实际 %T", value)
	}
	order := []string{}
	for _, field := range object.Fields() {
		order = append(order, field.Key)
	}
	want := "zeta,alpha,middle"
	if joined := join(order); joined != want {
		t.Errorf("键序应当是声明序：got %s want %s", joined, want)
	}
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func runYAMLCase(c *pyjson.Object) *pyjson.Object {
	result := any(nil)
	if value, err := pyyaml.SafeLoad(golden.Str(c, "text")); err != nil {
		result = pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))
	} else {
		result = pyyaml.ShapeOf(value)
	}
	return pyjson.NewObjectFrom(pyjson.F("result", result), pyjson.F("calls", []any{}))
}

// isErrorResult 看信封里的 `result` 是不是错误形状（与 regen.py 的 `error_shape` 同形）。
func isErrorResult(value any) bool {
	object := golden.Obj(value)
	if object == nil {
		return false
	}
	inner := golden.Obj(golden.Value(object, "result"))
	if inner == nil {
		return false
	}
	_, ok := inner.Get("error")
	return ok
}

func join(items []string) string {
	out := ""
	for index, item := range items {
		if index > 0 {
			out += ","
		}
		out += item
	}
	return out
}

func firstChars(text string, limit int) string {
	if len([]rune(text)) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}

func trim(text string, limit int) string {
	if len([]rune(text)) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}
