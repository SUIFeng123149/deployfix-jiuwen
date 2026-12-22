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

// `webstatic` 金标重放（P3 第八块）。
//
// 冻的是什么（判据 → 冻住的到底是什么）：
//
//   - **常量表**：目录名 / 文件名 / Content-Type / Cache-Control / **字节数 + sha256** /
//     `/` 是唯一一条静态路由且只有 GET / **没有任何 Mount**；
//   - **首页**：`GET /` 与 `GET /?token=…` 的 200 + Content-Type + Cache-Control
//     （**页面身份**——字节数 / sha256 / Content-Length——自 v0.56.56 起**不在这两条用例里**：
//     界面源换成了 Go 侧那份，随时会改；它由 `constants` 用例的 `INDEX_BYTES` / `INDEX_SHA256`
//     与 `assembly_test.go` 的 `TestEmbeddedIndexMatchesConstants` 单点承担，见 `DECISIONS` D66）；
//   - **方法判定**：`HEAD` / `POST` / `PUT` / `DELETE` 一律 `405 + Allow: GET` +
//     `{"detail":"Method Not Allowed"}`（**HEAD 也是 405** —— 别把它当"GET 的顺带"）；
//   - **只有 `/` 一条路由**：`/nope`、`/nope` 的 POST、`/assets/app.js`、
//     **`/static/index.html`（文件真的存在也一样）**、`/index.html`、`/static/`
//     一律 `404 {"detail":"Not Found"}`。
//
// **注入面**：这一域**没有**假文件系统 / 假子进程 / 假时钟（`calls` 恒为 `[]`）——
// 参考实现的静态面没有可注入的机器原语。Go 侧读的是 `go:embed` 的字节；
// "本层不碰机器、不新增闸门"由 `assembly_test.go` 的源码守卫单独钉（别在金标里验闸门）。
//
// `next` 用的是**真** `internal/httpapi` 面（不是测试自己写的假 404）——
// `/nope` 那条判据要的是 FastAPI 形状的 `{"detail":"Not Found"}`，那个形状归
// `internal/httpapi` 的 `notFound`，本层只负责"把非 `/` 的请求原样透传"。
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

// runWebstaticCase `fn` 分派（与 regen.py 的 DISPATCH **一一对应**）。
func runWebstaticCase(t *testing.T, deps webstatic.Deps, handler http.Handler,
	c *pyjson.Object) any {
	t.Helper()
	switch fn := golden.Str(c, "fn"); fn {
	case "request":
		return pyjson.NewObjectFrom(
			pyjson.F("result", recordResponse(golden.Str(c, "method"),
				golden.Str(c, "path"), handler)),
			// 这一层一个注入的机器原语都没有 ⇒ **空表本身就是判据**（见 regen.py 文件头）。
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

// recordResponse 是 regen 侧 `record_of(response)` 的 Go 对位：状态码 + 四个头 + 体。
//
// 三处**必须与真服务器的语义对齐**，否则记录出来的形状是"recorder 的形状"而不是"响应的形状"：
//
//   - `net/http` 对 **HEAD** 会**丢掉响应体但保留 `Content-Length`**（参考侧的 `httpx`
//     拿到的也是空体 + `content-length: 31`）⇒ 这里照服务器语义把体归一成空；
//   - `httptest.ResponseRecorder` 不像真服务器那样自动把 `Content-Length` 写进头表 ⇒
//     头里没有时就按"服务器会写上去的那个值"（写完的字节数）补上。
//     真机验收 `acceptance/38` 在**真端口**上逐头核对同一批判据（那里没有这层归一）；
//   - **`text/html` 的响应不记页面身份**（`bytes` / `sha256` / `content_length`）——
//     v0.56.56 换锚：界面源是 Go 侧那份，改界面不该等于改金标。掩码口径与
//     `testdata/golden/webstatic/regen.py` 的 `record_of` **逐字对齐**（见 D66）。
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
	// ⚠ **HTML 响应的"页面身份"不进契约**（v0.56.56 换锚，见 `constants.go` 的
	// `SourceRelativePath` 注释与 `DECISIONS` D66）：界面源是 Go 侧那份，随时会被改；
	// 把它按字节冻进"参考实现记录"会让每次界面改动都变成"改金标"。
	// 这条判据改由 `IndexBytes` / `IndexSHA256`（`assembly_test.go` 的
	// `TestEmbeddedIndexMatchesConstants` + 金标 `constants` 用例 + 真机 `acceptance/38`
	// ④.7/④.8）承担 —— 与 regen 侧 `record_of` 的掩码口径**逐条对齐**。
	if !strings.HasPrefix(contentType, "text/html") {
		fields = append(fields,
			pyjson.F("content_length", contentLength),
			pyjson.F("bytes", len(body)),
			pyjson.F("sha256", golden.Sha256Hex(body)))
	}
	// 与 regen 侧同一个口径：短响应体（405 / 404 的 JSON）连**原文**一起进契约。
	if len(body) > 0 && len(body) <= webstatic.TextLimit {
		fields = append(fields, pyjson.F("text", string(body)))
	}
	return pyjson.NewObjectFrom(fields...)
}
