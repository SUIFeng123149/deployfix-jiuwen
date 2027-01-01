package pyjson_test

import (
	"encoding/json"
	"strconv"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

func TestGoldenPyjson(t *testing.T) {
	// 用例条数与 cases.json 对账（改完 cases.json 记得同步改这里；少一条就是"用例被静默丢掉"）。
	const wantCases = 57

	cases, expected, err := golden.Load("pyjson")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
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

func mustSerialize(t *testing.T, v any) string {
	t.Helper()
	text, err := pyjson.Serialize(v)
	if err != nil {
		t.Fatalf("Serialize(%v) 报错：%v", v, err)
	}
	return text
}

func runPyjsonCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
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
