package tools

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

func TestHTTPProbeSaysAStaticShellIsNotHealthEvidence(t *testing.T) {
	shell := "<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head><title>若依管理系统</title></head>\n" +
		"<body>\n<div id=\"app\"></div>\n<script type=\"module\" src=\"/src/main.js\"></script>\n</body>\n</html>"
	probe := func(body string, headers [][2]string) ToolResult {
		deps := Deps{HTTP: func(req HTTPRequest) (*HTTPResponse, error) {
			return &HTTPResponse{Status: 200, Headers: headers, Body: []byte(body)}, nil
		}}
		return HTTPProbe(deps, pyjson.NewObjectFrom(pyjson.F("url", "http://127.0.0.1:80/")), &ToolContext{})
	}
	html := [][2]string{{"Content-Type", "text/html; charset=utf-8"}}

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
	if strings.Index(got.Output, "⚠ 这是静态页/SPA 外壳") >
		strings.Index(got.Output, "响应头: ") {
		t.Fatalf("说明应该紧跟判定、排在响应头之前：%q", got.Output)
	}

	got = probe(`{"code":200,"data":{"token":"x"}}`,
		[][2]string{{"Content-Type", "application/json"}})
	if strings.Contains(got.Output, "静态页/SPA 外壳") {
		t.Fatalf("JSON 200 不许被判成静态页：%q", got.Output)
	}
	if !got.OK {
		t.Fatalf("真接口的 200 必须仍是「通过」：%q", got.Output)
	}

	got = probe("<html><body><h1>hello</h1></body></html>", html)
	if strings.Contains(got.Output, "静态页/SPA 外壳") {
		t.Fatalf("普通 HTML 页不是「外壳」：%q", got.Output)
	}
	if !got.OK {
		t.Fatalf("普通 HTML 页的 200 必须仍是「通过」：%q", got.Output)
	}

	got = probe(shell, [][2]string{{"Content-Type", "text/plain"}})
	if strings.Contains(got.Output, "静态页/SPA 外壳") {
		t.Fatalf("非 HTML 响应体不算外壳：%q", got.Output)
	}
	if !got.OK {
		t.Fatalf("非 HTML 响应体的 200 必须仍是「通过」：%q", got.Output)
	}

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
