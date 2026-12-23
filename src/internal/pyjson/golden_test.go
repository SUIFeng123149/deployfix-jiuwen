package pyjson_test

import (
	"encoding/json"
	"strconv"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// `pyjson` 金标重放（P3 第七块）。
//
// 冻的是**浮点 → 文本**的每一维判据（判据 → 冻住的到底是什么）：
//
//	① 阈值   —— 定点/指数的**分界**在 `decpt <= -4 || decpt > 16`（`1e15`/`1e16`、`1e-4`/`1e-5` 两侧）；
//	② 写法   —— 指数是 `e` + 符号 + **至少两位**数字（`e+16` / `e-05` / `e+308`），定点档补 `.0`；
//	③ 字面量 —— 非有限值是 `NaN` / `Infinity` / `-Infinity`（`json.dumps` 那一层，**不是** `repr` 的小写）；
//	④ 真路径 —— 浮点嵌进对象后走 `Serialize` / `SerializeCompact` 两种分隔符也得逐字节对。
//
// **注入面：没有**（这一层是纯函数：不读机器 / 不写机器 / 不起子进程 / 不出网 / 不读时钟）
// ⇒ 假件一个都没有，`calls` 恒为空表；"零机器面"由 `assembly_test.go` 的**源码守卫**逐字钉住
// （go-lessons 第 176 / 193 条：没有原语可挂的闸门不许造）。
// `GateEnv` 一律"全开"这条**在本域不适用**（本包没有闸门，也没有 GateEnv）。
func TestGoldenPyjson(t *testing.T) {
	// 用例条数与 cases.json 对账（改完 cases.json 记得同步改这里；少一条就是"用例被静默丢掉"）。
	const wantCases = 57

	cases, expected, err := golden.Load("pyjson")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	// 允许差异清单必须**逐条写理由**（能改 Go 就别登记差异）——本域一个都没有。
	allowed, err := golden.LoadAllowed("pyjson")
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
		got := runPyjsonCase(t, c)
		if reason, overridden := allowed[id]; overridden {
			if reason.GoResult == "error" && got != nil {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错", id, reason.Reason)
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
				shortenPyjson(wantCanon, 1600), shortenPyjson(gotCanon, 1600))
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func shortenPyjson(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}

// caseFloat 取用例里的浮点真值 —— **入径形状必须逐个写清**（go-lessons 第 158 条：
// "漏一档 = 静默失效"）。金标是 `golden.Load` 用 `pyjson.Decode`（`UseNumber`）读进来的，
// 所以数字到这儿是 `json.Number`；`int`/`int64`/`float64` 三档留着是为了**别处**复用这个
// helper 时不静默落空（落进 default 就当场红，而不是当成 0）。
func caseFloat(t *testing.T, c *pyjson.Object) float64 {
	t.Helper()
	switch value := golden.Value(c, "value").(type) {
	case json.Number:
		f, err := value.Float64()
		if err != nil {
			t.Fatalf("用例 %s 的 value 不是浮点：%v", golden.Str(c, "id"), err)
		}
		return f
	case float64:
		return value
	case int:
		return float64(value)
	case int64:
		return float64(value)
	default:
		t.Fatalf("用例 %s 的 value 形状没覆盖：%T（go-lessons 第 158 条）",
			golden.Str(c, "id"), value)
		return 0
	}
}

// mustSerialize 走**生产的那条路**（`Serialize`）把浮点写成文本：非有限值也必须成功
// （`json.dumps` 的默认 `allow_nan=True` 不报错；报错的那一档是 `Serialize` 不该有的开关）。
func mustSerialize(t *testing.T, v any) string {
	t.Helper()
	text, err := pyjson.Serialize(v)
	if err != nil {
		t.Fatalf("Serialize(%v) 报错：%v", v, err)
	}
	return text
}

// ── 逐条用例（`fn` 分派：与 regen.py 的 DISPATCH **一一对应**）────────────────
func runPyjsonCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	// 本域没有注入面 ⇒ 每一条用例的 `calls` 都必须是空表（与 regen 侧 list(CALLS) 对齐）。
	emptyCalls := []any{}
	switch fn := golden.Str(c, "fn"); fn {
	case "float_text":
		// 参考侧：repr(v) 与 json.dumps(v)（有限值两者必然相同）。
		value := caseFloat(t, c)
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(
				pyjson.F("repr", pyjson.FormatFloat(value)),
				pyjson.F("dumps", mustSerialize(t, value)))),
			pyjson.F("calls", emptyCalls))

	case "in_object":
		// 参考侧：json.dumps({"v": v}, separators=…) —— 浮点嵌进对象后的真路径。
		value := caseFloat(t, c)
		obj := pyjson.NewObjectFrom(pyjson.F("v", value))
		compact, err := pyjson.SerializeCompact(obj)
		if err != nil {
			t.Fatalf("SerializeCompact 报错：%v", err)
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(
				pyjson.F("spaced", mustSerialize(t, obj)),
				pyjson.F("compact", compact))),
			pyjson.F("calls", emptyCalls))

	case "nonfinite_text":
		// 参考侧：json.dumps(float("nan"|"inf"|"-inf")) ⇒ NaN / Infinity / -Infinity。
		value, err := strconv.ParseFloat(golden.Str(c, "literal"), 64)
		if err != nil {
			t.Fatalf("用例 %s 的 literal 解析失败：%v", golden.Str(c, "id"), err)
		}
		obj := pyjson.NewObjectFrom(pyjson.F("v", value))
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(
				pyjson.F("dumps", mustSerialize(t, value)),
				pyjson.F("in_object", mustSerialize(t, obj)))),
			pyjson.F("calls", emptyCalls))

	case "bad_literal":
		// 参考侧抛 ValueError ⇒ 金标是 {"error": "<EXC>"}（只冻类名）。
		// 两侧都必须**响亮报错**，不许静默给 0/空串。
		if _, err := strconv.ParseFloat(golden.Str(c, "literal"), 64); err == nil {
			t.Errorf("用例 %s：垃圾字面量被 Go 静默接受了（参考实现报 ValueError）",
				golden.Str(c, "id"))
		}
		return pyjson.NewObjectFrom(
			pyjson.F("result", pyjson.NewObjectFrom(pyjson.F("error", "<EXC>"))),
			pyjson.F("calls", emptyCalls))

	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}
