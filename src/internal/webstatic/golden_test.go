package webstatic_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/webstatic"
)

func TestGoldenWebstatic(t *testing.T) {
	const wantCases = 13 // 与 cases.json 的 cases 条数对账（少一条 = 用例被静默丢掉）

	cases, expected, err := golden.Load("webstatic")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("webstatic")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	deps := webstatic.System(systemOptions(nil))
	handler := deps.Handler(httpapi.New(httpapi.Deps{Version: "0.0.0"}).Handler())

	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		got := runWebstaticCase(t, deps, handler, c)
		if reason, overridden := allowed[id]; overridden {
			t.Errorf("%s 被登记成允许差异（%s），但本域不该有差异", id, reason.Reason)
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, wantCanon, gotCanon)
		}
	}
	if seen != wantCases {
		t.Errorf("金标里共有 %d 条用例，实际遍历到 %d 条", wantCases, seen)
	}
}

func runWebstaticCase(t *testing.T, deps webstatic.Deps, handler http.Handler,
	c *pyjson.Object) any {
	t.Helper()
	switch fn := golden.Str(c, "fn"); fn {
	case "request":
		return pyjson.NewObjectFrom(
			pyjson.F("result", recordResponse(golden.Str(c, "method"),
				golden.Str(c, "path"), handler)),
			pyjson.F("calls", []any{}))
	case "constants":
		return pyjson.NewObjectFrom(
			pyjson.F("result", webstatic.Constants()),
			pyjson.F("calls", []any{}))
	default:
		t.Fatalf("未知 fn：%s", fn)
		return nil
	}
}

func recordResponse(method, path string, handler http.Handler) *pyjson.Object {
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(method, path, nil))
	result := recorder.Result()
	body := recorder.Body.Bytes()
	written := len(body)
	if method == http.MethodHead {
		body = nil
	}
	contentLength := result.Header.Get("Content-Length")
	if contentLength == "" {
		contentLength = strconv.Itoa(written)
	}
	contentType := result.Header.Get("Content-Type")
	fields := []pyjson.Field{
		pyjson.F("status", result.StatusCode),
		pyjson.F("content_type", contentType),
		pyjson.F("cache_control", result.Header.Get("Cache-Control")),
		pyjson.F("allow", result.Header.Get("Allow")),
	}
	if !strings.HasPrefix(contentType, "text/html") {
		fields = append(fields,
			pyjson.F("content_length", contentLength),
			pyjson.F("bytes", len(body)),
			pyjson.F("sha256", golden.Sha256Hex(body)))
	}
	if len(body) > 0 && len(body) <= webstatic.TextLimit {
		fields = append(fields, pyjson.F("text", string(body)))
	}
	return pyjson.NewObjectFrom(fields...)
}
