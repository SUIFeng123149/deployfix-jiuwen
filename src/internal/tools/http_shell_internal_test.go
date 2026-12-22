package tools

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// ⑪「静态页 200 即当部署成功」（v0.56.99，真机 `se10b382021`）：
// 那次的"健康证据"是 4 个 200 —— 全是 vite 的**开发页外壳**（`<div id="app">` +
// `<script type="module" src="/src/main.js">`），而后端 8080 全程 `ECONNREFUSED`
// （vite 日志 `http proxy error: /captchaImage`）。工具必须自己把这句话说出来，
// 否则"HTTP 200"就会被读成"应用可用"。
func TestHTTPProbeSaysAStaticShellIsNotHealthEvidence(t *testing.T) {
	// 真机同形的开发页外壳（vite index.html 的骨架）
	shell := "<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head><title>若依管理系统</title></head>\n" +
		"<body>\n<div id=\"app\"></div>\n<script type=\"module\" src=\"/src/main.js\"></script>\n</body>\n</html>"
	probe := func(body string, headers [][2]string) ToolResult {
		deps := Deps{HTTP: func(req HTTPRequest) (*HTTPResponse, error) {
			return &HTTPResponse{Status: 200, Headers: headers, Body: []byte(body)}, nil
		}}
		return HTTPProbe(deps, pyjson.NewObjectFrom(pyjson.F("url", "http://127.0.0.1:80/")), &ToolContext{})
	}
	html := [][2]string{{"Content-Type", "text/html; charset=utf-8"}}

	// ① 外壳 200：判定行如实说"HTTP 这一层符合预期"，但 **OK 必须是 false**
	// （v0.56.103，P2-⑦ 判据③：v0.56.99 只加了一句附注，机器面全读成"通过"）。
	got := probe(shell, html)
	if got.OK {
		t.Fatalf("静态外壳的 200 不许算「通过」——采集器/onMarkDone 判的都是 OK：%q", got.Output)
	}
	if !strings.Contains(got.Output, "HTTP 层）") {
		t.Fatalf("判定行必须把「HTTP 符合预期」与「证据无效」分开说：%q", got.Output)
	}
	if !strings.Contains(got.Output, "⚠ 这是静态页/SPA 外壳") ||
		!strings.Contains(got.Output, "不等于应用可用") {
		t.Fatalf("外壳 200 必须自带「这不是健康证据」的说明：%q", got.Output)
	}
	// 说明必须排在"响应头/响应体"之前 —— 别让模型只读到最后一行
	if strings.Index(got.Output, "⚠ 这是静态页/SPA 外壳") >
		strings.Index(got.Output, "响应头: ") {
		t.Fatalf("说明应该紧跟判定、排在响应头之前：%q", got.Output)
	}

	// ② 真接口（JSON）：一个字的说明都不加，OK 照旧。
	got = probe(`{"code":200,"data":{"token":"x"}}`,
		[][2]string{{"Content-Type", "application/json"}})
	if strings.Contains(got.Output, "静态页/SPA 外壳") {
		t.Fatalf("JSON 200 不许被判成静态页：%q", got.Output)
	}
	if !got.OK {
		t.Fatalf("真接口的 200 必须仍是「通过」：%q", got.Output)
	}

	// ③ 服务端渲染的普通 HTML 页（没有外壳特征）：不加说明，OK 照旧。
	got = probe("<html><body><h1>hello</h1></body></html>", html)
	if strings.Contains(got.Output, "静态页/SPA 外壳") {
		t.Fatalf("普通 HTML 页不是「外壳」：%q", got.Output)
	}
	if !got.OK {
		t.Fatalf("普通 HTML 页的 200 必须仍是「通过」：%q", got.Output)
	}

	// ④ Content-Type 不是 text/html：即使 body 里碰巧有 `id="app"` 也不加说明。
	got = probe(shell, [][2]string{{"Content-Type", "text/plain"}})
	if strings.Contains(got.Output, "静态页/SPA 外壳") {
		t.Fatalf("非 HTML 响应体不算外壳：%q", got.Output)
	}
	if !got.OK {
		t.Fatalf("非 HTML 响应体的 200 必须仍是「通过」：%q", got.Output)
	}

	// ⑤ 每个外壳特征各自都能被认出来（且只认这些 —— 见下一条）。
	shellBodies := []string{
		"<html><body><div id=\"app\"></div></body></html>",
		"<html><body><div id='app'></div></body></html>",
		"<html><body><div id=\"root\"></div></body></html>",
		"<html><body><script src=\"/src/main.js\"></script></body></html>",
		"<html><body><script type=\"module\" src=\"/assets/index-abc.js\"></script></body></html>",
	}
	for _, body := range shellBodies {
		if staticShellNote(html, body) == "" {
			t.Fatalf("外壳特征没被认出来：%s", body)
		}
	}
	// ⑥ 不含任何外壳特征的 HTML 一律不认（宁可漏报，不许把正常页面说成"证据无效"）。
	for _, body := range []string{
		"<html><body><h1>hello</h1></body></html>",
		"<html><body><div class=\"app\"></div></body></html>",
		"<html><body><script src=\"/bundle.js\"></script></body></html>",
	} {
		if note := staticShellNote(html, body); note != "" {
			t.Fatalf("不该认成外壳：%s ⇒ %s", body, note)
		}
	}
}
