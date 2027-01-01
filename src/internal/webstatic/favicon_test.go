package webstatic_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/webstatic"
)

func TestFaviconIsServedAtRootPath(t *testing.T) {
	system := webstatic.System(systemOptions(nil))
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"detail":"Not Found"}`))
	})
	handler := system.Handler(next)

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", webstatic.FaviconPath, nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET %s 应当 200，实际 %d（体 %q）", webstatic.FaviconPath, recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != webstatic.FaviconContentType {
		t.Errorf("Content-Type 不对：%q（want %q）", got, webstatic.FaviconContentType)
	}
	if got := recorder.Header().Get("Cache-Control"); got != webstatic.IndexCacheControl {
		t.Errorf("Cache-Control 不对：%q（want %q）", got, webstatic.IndexCacheControl)
	}
	embedded, err := system.FaviconBytes()
	if err != nil {
		t.Fatalf("读嵌入的图标失败：%v", err)
	}
	if !bytes.Equal(recorder.Body.Bytes(), embedded) {
		t.Errorf("响应体与嵌入的图标不一致：%d 字节 vs %d 字节",
			recorder.Body.Len(), len(embedded))
	}
	if recorder.Body.Len() < 6 || recorder.Body.Bytes()[0] != 0 || recorder.Body.Bytes()[1] != 0 ||
		recorder.Body.Bytes()[2] != 1 || recorder.Body.Bytes()[3] != 0 {
		t.Errorf("响应体不像 .ico（头 6 字节：% x）", recorder.Body.Bytes()[:min(6, recorder.Body.Len())])
	}
}

func TestFaviconRejectsNonGet(t *testing.T) {
	system := webstatic.System(systemOptions(nil))
	handler := system.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	for _, method := range []string{"HEAD", "POST", "PUT", "DELETE"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(method, webstatic.FaviconPath, nil))
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s 应当 405，实际 %d", method, webstatic.FaviconPath, recorder.Code)
		}
		if got := recorder.Header().Get("Allow"); got != webstatic.IndexRouteMethod {
			t.Errorf("%s %s 的 Allow 头不对：%q", method, webstatic.FaviconPath, got)
		}
	}
}

func TestFaviconDoesNotSwallowOtherPaths(t *testing.T) {
	system := webstatic.System(systemOptions(nil))
	called := []string{}
	handler := system.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = append(called, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	for _, path := range []string{"/nope", "/index.html", "/static/index.html", "/favicon.png"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest("GET", path, nil))
		if recorder.Code != http.StatusNotFound {
			t.Errorf("%s 应当原样透传给 next（404），实际 %d", path, recorder.Code)
		}
	}
	if len(called) != 4 {
		t.Errorf("透传次数不对：%v", called)
	}
}

func TestEmbeddedFaviconMatchesAssets(t *testing.T) {
	system := webstatic.System(systemOptions(nil))
	embedded, err := system.FaviconBytes()
	if err != nil {
		t.Fatalf("读嵌入的图标失败：%v", err)
	}
	source, err := os.ReadFile(filepath.Join(golden.Root(), "assets", "deployfix.ico"))
	if err != nil {
		t.Fatalf("读 assets/deployfix.ico 失败：%v", err)
	}
	if !bytes.Equal(embedded, source) {
		t.Fatalf("嵌入的 favicon 与 assets/deployfix.ico 不一致（%d vs %d 字节）—— "+
			"跑 `cp assets/deployfix.ico internal/webstatic/static/favicon.ico` 重新拷一份",
			len(embedded), len(source))
	}
}

func min(left int, right int) int {
	if left < right {
		return left
	}
	return right
}
