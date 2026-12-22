package tools

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// ⑬「只能 GET」审计缺口（P1-⑦，tool-design-audit.md §3 硬缺口 2）：
// `HTTPRequest` 里原本**没有 Method 字段**，`gatedHTTP` 写死 `http.MethodGet`，
// 于是"需要登录/提交才能验证的接口"只剩 `curl`（T2 审批）一条路，审批一拒模型就只能猜。
//
// 判据：① 默认仍是 GET（老调用点零改动）；② method/headers/body 真传到了 HTTP 原语；
// ③ 非法 method、GET/HEAD 带 body 都在**出网之前**被拒（不是发出了再报错）。
func TestHTTPProbeSendsMethodHeadersAndBody(t *testing.T) {
	var seen HTTPRequest
	deps := Deps{HTTP: func(req HTTPRequest) (*HTTPResponse, error) {
		seen = req
		return &HTTPResponse{Status: 200, Headers: [][2]string{{"Content-Type", "application/json"}},
			Body: []byte(`{"code":200}`)}, nil
	}}

	// ① 默认：GET + 零 body（与改前逐字节一致）
	got := HTTPProbe(deps, pyjson.NewObjectFrom(pyjson.F("url", "http://127.0.0.1:8085/x")), &ToolContext{})
	if !got.OK {
		t.Fatalf("默认 GET 探测应通过：%q", got.Output)
	}
	if seen.Method != "GET" || len(seen.Body) != 0 {
		t.Fatalf("默认应是 GET 且无 body，得到 method=%q body=%q", seen.Method, seen.Body)
	}
	if len(seen.Headers) != 1 || seen.Headers[0][0] != "User-Agent" {
		t.Fatalf("默认只需带 User-Agent，得到 %v", seen.Headers)
	}
	if strings.Contains(got.Output, "HTTP GET ") {
		t.Fatalf("GET 的首行不该写方法（金标形状）：%q", got.Output)
	}

	// ② POST + 自定义头 + 请求体：三样都要原样到原语
	args := pyjson.NewObjectFrom(
		pyjson.F("url", "http://127.0.0.1:8085/login"),
		pyjson.F("method", "post"),
		pyjson.F("headers", pyjson.NewObjectFrom(
			pyjson.F("Content-Type", "application/json"),
			pyjson.F("Authorization", "Bearer abc"),
		)),
		pyjson.F("body", `{"user":"admin"}`),
	)
	got = HTTPProbe(deps, args, &ToolContext{})
	if !got.OK {
		t.Fatalf("POST 探测应通过：%q", got.Output)
	}
	if seen.Method != "POST" {
		t.Fatalf("method 小写应被归一成大写，得到 %q", seen.Method)
	}
	if string(seen.Body) != `{"user":"admin"}` {
		t.Fatalf("body 没传到原语：%q", seen.Body)
	}
	// 头按字典序：Authorization 在 Content-Type 之前，User-Agent 由工具补
	want := [][2]string{{"User-Agent", "DeployFix-http-probe/1.0"},
		{"Authorization", "Bearer abc"}, {"Content-Type", "application/json"}}
	if len(seen.Headers) != len(want) {
		t.Fatalf("头数量不对：%v", seen.Headers)
	}
	for i := range want {
		if seen.Headers[i] != want[i] {
			t.Fatalf("第 %d 个头不对：want %v got %v", i, want[i], seen.Headers[i])
		}
	}
	// 首行要写方法 —— "探的是哪个动词"必须留在证据里
	if !strings.Contains(got.Output, "HTTP POST 200") {
		t.Fatalf("非 GET 首行应写方法：%q", got.Output)
	}
	if got.Data == nil {
		t.Fatal("Data 不该为空")
	}
	if method, _ := got.Data.Get("method"); method != "POST" {
		t.Fatalf("非 GET 的 Data 要带 method：%v", method)
	}

	// ③ headers 用"对象字符串"形式传（模型爱这么写）也认
	seen = HTTPRequest{}
	args = pyjson.NewObjectFrom(
		pyjson.F("url", "http://127.0.0.1:8085/x"),
		pyjson.F("method", "PUT"),
		pyjson.F("headers", `{"X-Trace":"t1"}`),
		pyjson.F("body", "a=1"),
	)
	got = HTTPProbe(deps, args, &ToolContext{})
	if !got.OK || seen.Method != "PUT" || len(seen.Body) == 0 {
		t.Fatalf("字符串形态的 headers 也要认：ok=%v method=%q body=%q output=%q",
			got.OK, seen.Method, seen.Body, got.Output)
	}
	found := false
	for _, header := range seen.Headers {
		if header[0] == "X-Trace" && header[1] == "t1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("字符串 headers 里的 X-Trace 没解析出来：%v", seen.Headers)
	}
}

// 出网**之前**就要拒掉的情形 —— 别让模型以为"发过了但失败"。
func TestHTTPProbeRejectsBadMethodBeforeSending(t *testing.T) {
	calls := 0
	deps := Deps{HTTP: func(HTTPRequest) (*HTTPResponse, error) {
		calls++
		return &HTTPResponse{Status: 200}, nil
	}}

	cases := []struct {
		name string
		args *pyjson.Object
		want string
	}{
		{"非法方法", pyjson.NewObjectFrom(pyjson.F("url", "http://h/x"),
			pyjson.F("method", "OPTIONS")), "method 不支持: OPTIONS"},
		{"GET 带 body", pyjson.NewObjectFrom(pyjson.F("url", "http://h/x"),
			pyjson.F("body", "a=1")), "GET 不能带 body"},
		{"HEAD 带 body", pyjson.NewObjectFrom(pyjson.F("url", "http://h/x"),
			pyjson.F("method", "HEAD"), pyjson.F("body", "a=1")), "HEAD 不能带 body"},
	}
	for _, item := range cases {
		got := HTTPProbe(deps, item.args, &ToolContext{})
		if got.OK || !strings.Contains(got.Output, item.want) {
			t.Fatalf("%s：期望含 %q，得到 ok=%v output=%q", item.name, item.want, got.OK, got.Output)
		}
	}
	if calls != 0 {
		t.Fatalf("这些情形必须在出网之前拒掉，实际调了 %d 次 HTTP", calls)
	}
}
