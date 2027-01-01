package web_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/web"
	"deployfix/src/internal/webstatic"
)

// TestRootServesTheEmbeddedIndex `/` 必须返回带当前服务端版本的首页。
func TestRootServesTheEmbeddedIndex(t *testing.T) {
	system := buildTestSystem(t, nil)
	handler := system.Handler()

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	body := recorder.Body.Bytes()
	if recorder.Code != http.StatusOK {
		t.Fatalf("`GET /` 应当是 200（引擎起来之后 `/` 不能是 404 白屏），实际 %d", recorder.Code)
	}
	if len(body) == 0 || !strings.Contains(string(body), `const UI_VERSION = "0.0.0-test";`) {
		t.Fatalf("`GET /` 的页面没有注入当前服务端版本")
	}
	if got := recorder.Header().Get("Content-Type"); got != webstatic.IndexContentType {
		t.Errorf("`GET /` 的 Content-Type 应当是 %q，实际 %q", webstatic.IndexContentType, got)
	}
	if got := recorder.Header().Get("Cache-Control"); got != webstatic.IndexCacheControl {
		t.Errorf("`GET /` 的 Cache-Control 应当是 %q，实际 %q", webstatic.IndexCacheControl, got)
	}
}

func TestRootRejectsNonGetMethods(t *testing.T) {
	system := buildTestSystem(t, nil)
	handler := system.Handler()
	for _, method := range []string{http.MethodHead, http.MethodPost, http.MethodDelete} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(method, "/", nil))
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s / 应当是 405，实际 %d", method, recorder.Code)
		}
		if got := recorder.Header().Get("Allow"); got != webstatic.IndexRouteMethod {
			t.Errorf("%s / 的 Allow 应当是 %q，实际 %q", method, webstatic.IndexRouteMethod, got)
		}
	}
}

func TestIndexHTMLPathWinsWhenGiven(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "index.html")
	marker := "<!DOCTYPE html><title>盘上那份</title>\n"
	if err := os.WriteFile(path, []byte(marker), 0o644); err != nil {
		t.Fatalf("写盘上首页失败：%v", err)
	}
	store, err := web.OpenSessions(home)
	if err != nil {
		t.Fatalf("开会话库失败：%v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	system := web.Build(web.SystemOptions{
		Version:    "0.0.0-test",
		Home:       home,
		ConfigFile: filepath.Join(home, "config.toml"),
		Token:      func() string { return "tok" },
		GateEnv:    func(string) string { return "" },
		Sessions:   store,
		IndexHTML:  path,
	})
	recorder := httptest.NewRecorder()
	system.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if got := recorder.Body.String(); got != marker {
		t.Errorf("`IndexHTML` 给了路径时 `/` 应当回盘上那份：\n want %q\n  got %q", marker, got)
	}
}

// TestUnknownPathsStillGoToHTTPAPI 非 `/` 的路径仍然走 `internal/httpapi` 的 404 形状
// （本层只接管一条路径，不吞其它）。
func TestUnknownPathsStillGoToHTTPAPI(t *testing.T) {
	system := buildTestSystem(t, nil)
	handler := system.Handler()
	for _, path := range []string{"/nope", "/static/index.html", "/index.html"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusNotFound {
			t.Errorf("%s 应当是 404（FastAPI 形状），实际 %d", path, recorder.Code)
		}
		if got := recorder.Body.String(); got != `{"detail":"Not Found"}` {
			t.Errorf("%s 的 404 体应当是 FastAPI 形状，实际 %q", path, got)
		}
	}
}
