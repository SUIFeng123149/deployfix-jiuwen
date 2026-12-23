package web_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/web"
	"deployfix/src/internal/webstatic"
)

// `engine serve` 那一条链的**入口判据**：`web.Build(...).Handler()` 就是交给
// `engine.Deps.RunApp` 的那个 `http.Handler`，所以"`/` 到底回什么"必须在**这一层**钉住 ——
// 金标冻的是 `internal/webstatic` 自己的服务面，冻不住"生产装配有没有把它接上"
// （§10.4 第 43 条：金标冻不住装配）。
//
// 没有这几条守卫，"接线被回退成 `return s.Server.Handler()`"就会一路绿到用户那里，
// 唯一的哨兵是 `acceptance/38` ④.4（真机起引擎）—— 那太远了。

// TestRootServesTheEmbeddedIndex `/` == `go:embed` 的那份首页（逐字节 + 四个头）。
func TestRootServesTheEmbeddedIndex(t *testing.T) {
	system := buildTestSystem(t, nil)
	handler := system.Handler()

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	body := recorder.Body.Bytes()
	if recorder.Code != http.StatusOK {
		t.Fatalf("`GET /` 应当是 200（引擎起来之后 `/` 不能是 404 白屏），实际 %d", recorder.Code)
	}
	digest := sha256.Sum256(body)
	if got := hex.EncodeToString(digest[:]); got != webstatic.IndexSHA256 {
		t.Errorf("`GET /` 的体 sha256 应当是 %s，实际 %s", webstatic.IndexSHA256, got)
	}
	if len(body) != webstatic.IndexBytes {
		t.Errorf("`GET /` 的体应当是 %d 字节，实际 %d", webstatic.IndexBytes, len(body))
	}
	if got := recorder.Header().Get("Content-Type"); got != webstatic.IndexContentType {
		t.Errorf("`GET /` 的 Content-Type 应当是 %q，实际 %q", webstatic.IndexContentType, got)
	}
	if got := recorder.Header().Get("Cache-Control"); got != webstatic.IndexCacheControl {
		t.Errorf("`GET /` 的 Cache-Control 应当是 %q，实际 %q", webstatic.IndexCacheControl, got)
	}
}

// TestRootRejectsNonGetMethods `/` 只认 GET（**HEAD 也 405** —— 参考实现的实测口径）。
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

// TestIndexHTMLPathWinsWhenGiven `IndexHTML` 显式给路径时走**盘上那份**
// （httpapi 的 `GET /{$}` → `http.ServeFile`），两条路不许打架。
//
// 为什么要钉：给了路径还让内嵌副本接管 `/`，金标 `http` 域的 `index_html` 用例
// 与"界面改了即生效"那条开发路径都会静默失效。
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
