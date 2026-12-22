package errs_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/errs"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
)

// 错误归一化/签名金标对账（阶段二）：
//   - normalize：归一化文本**逐字相同**；
//   - error_lines：行列表逐字相同（含按**字符**截断）；
//   - signature：sig_hash / kind / normalized_text / structured / raw_text 全同
//     —— sig_hash 是 KB `error_sigs` 的主键，差一个字符就等于把老案例丢了。
func TestGoldenErrs(t *testing.T) {
	cases, expected, err := golden.Load("errs")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("normalize", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "normalize_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := golden.Str(mustRecord(t, expected, "normalize", id), "text")
			if got := errs.Normalize(caseText(c)); got != want {
				t.Errorf("[%s] Normalize 不一致\n  参考: %q\n  Go  : %q", id, want, got)
			}
		}
	})

	t.Run("error_lines", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "error_lines_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := golden.StrList(mustRecord(t, expected, "error_lines", id), "lines")
			limit := int(golden.Int(c, "limit"))
			if limit == 0 {
				limit = 5
			}
			got := errs.FindErrorLines(caseText(c), limit)
			if strings.Join(got, "\u0000") != strings.Join(want, "\u0000") {
				t.Errorf("[%s] 错误行不一致\n  参考: %v\n  Go  : %v", id, want, got)
			}
		}
	})

	t.Run("signature", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "signature_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := mustRecord(t, expected, "signature", id)
			got := errs.ExtractSignature(caseText(c))

			if got.SigHash != golden.Str(want, "sig_hash") {
				t.Errorf("[%s] sig_hash=%s，参考 %s（归一化文本 %q）", id, got.SigHash,
					golden.Str(want, "sig_hash"), got.NormalizedText)
			}
			if got.Kind != golden.Str(want, "kind") {
				t.Errorf("[%s] kind=%s，参考 %s", id, got.Kind, golden.Str(want, "kind"))
			}
			if got.NormalizedText != golden.Str(want, "normalized_text") {
				t.Errorf("[%s] normalized_text 不一致\n  参考: %q\n  Go  : %q", id,
					golden.Str(want, "normalized_text"), got.NormalizedText)
			}
			if got.RawText != golden.Str(want, "raw_text") {
				t.Errorf("[%s] raw_text 不一致\n  参考: %q\n  Go  : %q", id,
					golden.Str(want, "raw_text"), got.RawText)
			}
			wantStructured := golden.Str(want, "structured_canon")
			if gotCanon := pyjson.CanonicalString(objectToAny(got.Structured)); gotCanon != wantStructured {
				t.Errorf("[%s] structured 不一致\n  参考: %s\n  Go  : %s", id, wantStructured, gotCanon)
			}
		}
	})
}

// caseText 复刻 regen.py 的 case_text（支持 text_prefix + repeat_char×repeat_times）。
func caseText(c *pyjson.Object) string {
	if text := golden.Str(c, "text"); text != "" || golden.Has(c, "text") {
		return text
	}
	return golden.Str(c, "text_prefix") + strings.Repeat(golden.Str(c, "repeat_char"),
		int(golden.Int(c, "repeat_times")))
}

func objectToAny(value any) any {
	switch x := value.(type) {
	case map[string]any:
		obj := pyjson.NewObject()
		for k, v := range x {
			obj.Set(k, objectToAny(v))
		}
		return obj
	default:
		return value
	}
}

func mustRecord(t *testing.T, expected *pyjson.Object, group, id string) *pyjson.Object {
	t.Helper()
	groupObj := golden.Obj(golden.Value(expected, group))
	if groupObj == nil {
		t.Fatalf("expected.json 里没有分组 %q", group)
	}
	record := golden.Obj(golden.Value(groupObj, id))
	if record == nil {
		t.Fatalf("expected.json 的 %s 里没有用例 %q", group, id)
	}
	return record
}
