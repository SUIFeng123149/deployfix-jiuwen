package webstatic_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/httpapi"
	"deployfix/src/internal/webstatic"
)

func TestEmbeddedIndexVersionIsInjected(t *testing.T) {
	raw, err := webstatic.System(systemOptions(nil)).Index()
	if err != nil {
		t.Fatalf("读嵌入首页失败：%v", err)
	}
	if !bytes.Contains(raw, []byte(webstatic.UIVersionPlaceholder)) {
		t.Fatalf("原始 index.html 里没有版本占位符；构建产物会缺少注入点")
	}
	deps := webstatic.System(webstatic.SystemOptions{
		GateEnv: func(string) string { return "" },
		Version: "9.8.7",
	})
	recorder := httptest.NewRecorder()
	deps.ServeIndex(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	body := recorder.Body.String()
	if !strings.Contains(body, `const UI_VERSION = "9.8.7";`) {
		t.Fatalf("首页没有把占位符替换成 Version")
	}
	if strings.Contains(body, webstatic.UIVersionPlaceholder) {
		t.Fatalf("首页仍残留版本占位符")
	}
}

// composedHandler 是生产组合：`webstatic` 在外、真 `internal/httpapi` 在里面。
func composedHandler() http.Handler {
	deps := webstatic.System(systemOptions(nil))
	return deps.Handler(httpapi.New(httpapi.Deps{Version: "0.0.0"}).Handler())
}

func TestHandlerOnlyTakesTheRootPath(t *testing.T) {
	deps := webstatic.System(systemOptions(nil))
	var taken []string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		taken = append(taken, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	})
	handler := deps.Handler(next)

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
		if got := recorder.Body.String(); got != webstatic.MethodNotAllowedBody {
			t.Errorf("%s / 的体应当是 %q，实际 %q", method, webstatic.MethodNotAllowedBody, got)
		}
	}
}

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

func TestRequestPathNeverReachesTheFilesystem(t *testing.T) {
	handler := composedHandler()
	deps := webstatic.System(systemOptions(nil))
	index, err := deps.IndexBytes()
	if err != nil {
		t.Fatalf("读嵌入的首页失败：%v", err)
	}
	head := index[:64]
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
