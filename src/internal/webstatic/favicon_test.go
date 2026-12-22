package webstatic_test

// 第十九条轨道：`/favicon.ico`（Go 侧新增的那条路由）的判据。
//
// 为什么加这条路由（用户 2026-09-23 报「任务栏与窗口上显示的图标还是黑色框的文件图标」）：
// D45 的窗口档是 **Edge 应用模式**（`msedge --app=<url>`），而**真机实测**（`WM_GETICON`
// 把那个窗口的图标取回来存 PNG）证明：它的任务栏/标题栏图标取自**页面 favicon**。
// 参考实现的界面跑在 pywebview（原生窗，图标来自 exe），所以它没有 favicon 也不缺什么；
// 换成 Edge 应用窗口之后，没有 favicon ⇒ Chromium 的默认空白页图标 —— 那正是用户看到的形状。
//
// 四条判据：
//
//	① 路由真的在：`GET /favicon.ico` → 200 + `image/x-icon` + 字节与嵌入的那份一致；
//	② 方法口径：非 GET（含 HEAD）→ 405 + `Allow: GET`（路由存在，只是不认别的方法）；
//	③ 别的路径不受影响：`/index.html` 之类照旧透传给 next（404 形状归 httpapi）；
//	④ **drift**：嵌入的那份与 `assets/deployfix.ico` **逐字节相同**（改了图标不重新拷 ⇒ 红）。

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
	// `.ico` 的魔数（`00 00 01 00`）—— 顺带证明发的真是图标而不是别的什么。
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

// TestEmbeddedFaviconMatchesAssets 是 **drift 守卫**：
// `internal/webstatic/static/favicon.ico` 与 `assets/deployfix.ico` 必须逐字节相同。
//
// 为什么必须有：换了图标只改 `assets/deployfix.ico`（客户端 exe 的 `.syso` 由
// `scripts/mkwinres` 从它生成）而忘了拷这一份，任务栏图标就会与 exe 图标**不一致** ——
// 那种漂移只有在用户眼里才看得见。判据落成红：`cp assets/deployfix.ico
// internal/webstatic/static/favicon.ico`。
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
