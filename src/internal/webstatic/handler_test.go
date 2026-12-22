package webstatic_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/webstatic"
)

// 服务面的专用单测（金标之外的那几条判据）。
//
// 金标冻的是"参考实现给的形状"；这里冻的是**这一层自己的边界**：
// 只接管 `/`（其余原样透传）、方法判定、以及"请求路径**永远**不会走到文件系统上"。

// composedHandler 是生产组合：`webstatic` 在外、真 `internal/httpapi` 在里面。
func composedHandler() http.Handler {
	deps := webstatic.System(systemOptions(nil))
	return deps.Handler(httpapi.New(httpapi.Deps{Version: "0.0.0"}).Handler())
}

// TestHandlerOnlyTakesTheRootPath：除了精确的 `/`，一律**原样**交给 next。
//
// 为什么必须逐条钉：本层"接管"的判据只有一条（`r.URL.Path == "/"`）——
// 一旦写成前缀/后缀/`HasSuffix` 匹配，`/static/index.html`（**文件真的在包里**）
// 就会被本层吐出去，而那正是参考实现里 404 的东西（§10.4 第 187 条同族：
// 判据放宽一格，金标照样绿）。
func TestHandlerOnlyTakesTheRootPath(t *testing.T) {
	deps := webstatic.System(systemOptions(nil))
	var taken []string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		taken = append(taken, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	})
	handler := deps.Handler(next)

	// ① 非 `/` 的路径必须**全部**透传（含那个"看起来像静态资源"的路径）。
	delegated := []string{"/nope", "/index.html", "/static/index.html",
		"/static/", "/assets/app.js", "/./index.html"}
	for _, path := range delegated {
		taken = nil
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if len(taken) != 1 || taken[0] != path {
			t.Errorf("%s 没有被原样透传给 next：taken=%v", path, taken)
		}
		if recorder.Code != http.StatusTeapot {
			t.Errorf("%s 被本层吃掉了（next 没被调用）：status=%d", path, recorder.Code)
		}
	}
	// ② `/` 与 `/?query` 必须**不**透传（本层自己服务）。
	for _, path := range []string{"/", "/?token=x", "/?a=1&b=2"} {
		taken = nil
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if len(taken) != 0 {
			t.Errorf("%s 被透传给了 next（本层应当自己服务）：taken=%v", path, taken)
		}
		if recorder.Code != http.StatusOK {
			t.Errorf("%s 的状态码应当是 200，实际 %d", path, recorder.Code)
		}
	}
}

// TestNonGetMethodsOnRootAreMethodNotAllowed：`/` 只认 GET（**HEAD 也 405**）。
//
// 参考实现（Starlette 这一版）**不给** `GET` 路由自动加 HEAD —— 而 Go 的 `ServeMux`
// 的 `GET` 模式**会**匹配 HEAD。把方法判定交给 mux（或把 `/` 注册成 `GET /{$}` 再交给
// `http.ServeFile`）就会得到"HEAD 200"，与参考实现的 405 分叉。所以这一条必须自己判，
// 并且逐方法钉住（含 OPTIONS / PATCH 这类没人会想到的）。
func TestNonGetMethodsOnRootAreMethodNotAllowed(t *testing.T) {
	handler := composedHandler()
	for _, method := range []string{http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodDelete, http.MethodPatch, http.MethodOptions} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(method, "/", nil))
		result := recorder.Result()
		if result.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s / 的状态码应当是 405，实际 %d", method, result.StatusCode)
		}
		if got := result.Header.Get("Allow"); got != webstatic.IndexRouteMethod {
			t.Errorf("%s / 的 Allow 应当是 %q，实际 %q", method, webstatic.IndexRouteMethod, got)
		}
		if got := result.Header.Get("Content-Type"); got != webstatic.ContentTypeJSON {
			t.Errorf("%s / 的 Content-Type 应当是 %q，实际 %q", method, webstatic.ContentTypeJSON, got)
		}
		// HEAD 的体由服务器丢掉，但那不属于**本层**的职责 —— 在本层写出的字节里
		// 依然必须是那句 405 的 JSON（`recordResponse` 才做服务器语义的归一）。
		if got := recorder.Body.String(); got != webstatic.MethodNotAllowedBody {
			t.Errorf("%s / 的体应当是 %q，实际 %q", method, webstatic.MethodNotAllowedBody, got)
		}
	}
}

// TestIndexResponseMatchesTheFrozenConstants：首页响应的四个头 + 体与常量表逐项一致。
//
// 这是"副本进包"这件事在**服务面**上的落点：字节数、sha256、Content-Type、
// Cache-Control 一个都不许飘（`/` 白屏与"回错字节"是这一层仅有的两种失败）。
func TestIndexResponseMatchesTheFrozenConstants(t *testing.T) {
	handler := composedHandler()
	for _, path := range []string{"/", "/?token=tok-golden"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		body := recorder.Body.Bytes()
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s 的状态码应当是 200，实际 %d", path, recorder.Code)
		}
		if got := recorder.Header().Get("Content-Type"); got != webstatic.IndexContentType {
			t.Errorf("%s 的 Content-Type 应当是 %q，实际 %q", path, webstatic.IndexContentType, got)
		}
		if got := recorder.Header().Get("Cache-Control"); got != webstatic.IndexCacheControl {
			t.Errorf("%s 的 Cache-Control 应当是 %q，实际 %q", path, webstatic.IndexCacheControl, got)
		}
		if got := recorder.Header().Get("Content-Length"); got != strconv.Itoa(webstatic.IndexBytes) {
			t.Errorf("%s 的 Content-Length 应当是 %d，实际 %q", path, webstatic.IndexBytes, got)
		}
		if len(body) != webstatic.IndexBytes {
			t.Errorf("%s 的体字节数应当是 %d，实际 %d", path, webstatic.IndexBytes, len(body))
		}
		if got := golden.Sha256Hex(body); got != webstatic.IndexSHA256 {
			t.Errorf("%s 的体 sha256 应当是 %s，实际 %s", path, webstatic.IndexSHA256, got)
		}
	}
}

// TestRequestPathNeverReachesTheFilesystem：**请求路径永远不参与文件系统访问**。
//
// 判据（不管 mux 最后回 301 还是 404，都必须成立）：响应里**绝不出现首页的字节**，
// 也绝不出现 200 + 首页那种"遍历成功了"的形状。
//
// 为什么这条只能在 Go 侧钉：`httpx`（参考侧 `TestClient` 的传输层）会**在客户端**
// 按 RFC 3986 做 remove_dot_segments，量到的只是"测试客户端的规范化"（regen.py 文件头
// 有实测记录，那三个路径在参考侧全被改成了别的路径）。真正的服务端行为由这里与
// 真机验收 `acceptance/38` 的**裸 TCP 请求行**（绕开客户端）各钉一遍。
func TestRequestPathNeverReachesTheFilesystem(t *testing.T) {
	handler := composedHandler()
	deps := webstatic.System(systemOptions(nil))
	index, err := deps.IndexBytes()
	if err != nil {
		t.Fatalf("读嵌入的首页失败：%v", err)
	}
	head := index[:64] // 首页开头那 64 字节（`<!DOCTYPE html>` 那一段）—— 只用来判"吐了首页"
	paths := []string{
		"/../index.html",
		"/..%2f..%2findex.html",
		"/%2e%2e/index.html",
		"/%2e%2e%2findex.html",
		"/static/../index.html",
		"/static/../../index.html",
		"/./index.html",
	}
	for _, path := range paths {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		body := recorder.Body.Bytes()
		if bytes.Contains(body, head) {
			t.Errorf("%s **吐出了首页的字节**（路径遍历被放行）：status=%d",
				path, recorder.Code)
		}
		if recorder.Code == http.StatusOK {
			t.Errorf("%s 竟然回 200（非 `/` 的路径一律不该由本层服务）：body=%d 字节",
				path, len(body))
		}
		if bytes.Contains(body, []byte(webstatic.StaticDirName+"/")) &&
			bytes.Contains(body, []byte(webstatic.IndexFileName)) {
			t.Errorf("%s 的回包里出现了静态目录路径（把内部布局漏出去了）：%q",
				path, string(body))
		}
	}
}
