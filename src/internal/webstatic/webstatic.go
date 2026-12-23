// Package webstatic 是 **UI 静态文件（`web/static/`）在 Go 引擎里的落点**（P3 第八块）。
//
// 参考实现：`web/app.py` 的
//
//	STATIC_DIR = Path(__file__).parent / "static"
//
//	@app.get("/")
//	def index():
//	    return FileResponse(STATIC_DIR / "index.html", headers={"Cache-Control": "no-store"})
//
// 这是整条 `engine serve` 链上**最后一块**：装配面（`internal/web.Build(...).Handler()`）
// 早就就绪，缺的是"首页那份字节住在哪" —— 没有它，引擎起来之后 `/` 是 404（**白屏**，
// 比一条 API 端点 404 更糟）。D35 ② 定的是倾向 ①：照 `internal/intake/templates` 的先例
// **逐字节拷一份副本进 Go 包 + `go:embed`**（`testdata/golden/webstatic/regen.py` 生成并进
// `artifacts()`，`--check` 能报"副本与源漂移"）。
//
// 效果：**引擎产物是单个二进制**，`/` 不依赖任何运行时文件（源码直跑 / `go run` /
// 冻结产物给的是同一份字节）。备选 ②（`internal/packaging` 把静态目录打进 bundle、
// 运行时按产物根解析）被否掉的代价正是"源码直跑时 `/` 仍是 404 + 需要一条资源缺失回退"。
//
// # 原语账（§10.4 第 176 / 193 条）
//
// 本层**一个机器原语都没有**：动作只有「读 `go:embed` 的字节 / 写 HTTP 响应体」——
// 不读盘、不写盘、不起子进程、不出网、不读时钟（`time.Time{}` 是**零值常量**，
// 不是读时钟：它让 `http.ServeContent` 不发 `Last-Modified`）。
// 所以**一道闸门都不新增** —— 造一个没有生产原语可挂的闸门，就是一条假的"已防护"证据。
// 结构上钉死它：`TestLayerOwnsNoPrimitiveAndDeclaresNoGate` 断言本包**连 `os` 都不 import**、
// 源码里不出现 `os.` / `net.` / `exec.` / `filepath.` / `time.Now(` / `DEPLOYFIX_`。
//
// # 两条最容易写错的地方（都是实测出来的，金标逐条冻着）
//
//   - **HEAD 也是 405**：Starlette 这一版不给 `GET` 路由自动加 HEAD ⇒ 参考实现的
//     `HEAD /` 是 `405 + Allow: GET`。而 Go 的 `ServeMux` 的 `GET` 模式**会**匹配 HEAD ——
//     所以方法判定必须由本层自己做（`Handler`），不许交给 mux 或 `http.ServeContent`。
//
//   - **只有 `/` 一条静态路由**：参考实现没有 `Mount`（`app.routes` 里数出来是空的）⇒
//     `/static/index.html` 与 `/index.html` 都是 `404 {"detail":"Not Found"}`，哪怕文件真的存在。
//     本层只接管 `r.URL.Path == "/"`，其余一律**原样**交给 `next`（httpapi 的 404 形状归它）。
//
//   - ⚠ **另有一条 Go 侧新增的路由 `/favicon.ico`**（参考实现里没有；第十九条轨道加）：
//     D45 的窗口档是 Edge 应用模式，**实测**那种窗口的任务栏/标题栏图标取自**页面 favicon**
//     ⇒ 没有它就只能是 Chromium 的默认空白页图标（用户 2026-09-23 报的"黑色框的文件图标"）。
//     首页那份字节是参考实现的副本（D52 冻结）不能加 `<link rel="icon">`，所以由**服务端**在
//     浏览器自动会问的那条路径上给出图标。常量在 `constants.go` 里**刻意不进 `Constants()`**
//     （那张表要逐字节对齐参考实现），判据在 `favicon_test.go`。
package webstatic

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"deployfix/src/internal/pyjson"
)

// 首页副本 + 图标（regen 拷进来的是首页那一份；图标是 Go 侧新增的，见包注释）。
//
//go:embed static/index.html static/favicon.ico
var staticFiles embed.FS

// InjectionPointCount 是这一层**直接持有**的注入点个数（装配守卫用它钉"别悄悄少一个"）。
//
// 口径与别的层一致：数是"本层要自己决定接什么"的那些缝。本层四条 —— 闸门读取（家族一致性 +
// 不新增闸门的自查）、首页字节的来源、静态资源在不在、**图标字节的来源**。
func InjectionPointCount() int { return 4 }

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（`DEPLOYFIX_*_ALLOW_*` 家族的唯一入口）。**必填**。
	//
	// 本层**不判**任何闸门（没有原语可判）：它只用于"本层不许自己定义闸门名"的一致性
	// 与真机验收的哨兵自查。**必填**是刻意的 —— 与 `internal/agentstdio` 同一条纪律：
	// 读机器的入口不许有"悄悄兜底"（默认 `os.Getenv` 会让本包 import `os`）。
	GateEnv func(string) string
	// Index 首页字节的来源（nil → `go:embed` 的副本）。
	Index func() ([]byte, error)
	// Favicon 图标字节的来源（nil → `go:embed` 的副本）。
	Favicon func() ([]byte, error)
	// Stat 静态资源的读面：返回 (目录在, 首页在)（nil → `go:embed` 的 `fs.Stat`）。
	Stat func() (bool, bool)
}

// Deps 是这一层的注入面（参考实现里"读机器"的每一步都在这里有对位）。
type Deps struct {
	GateEnv func(string) string
	Index   func() ([]byte, error)
	Favicon func() ([]byte, error)
	Stat    func() (bool, bool)
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不许装进 `any` 再判空（§10.4 第 69 条：值类型装箱进 `any`
// 之后永远不等于 nil，那样整张清单会静默失效）。
func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.GateEnv == nil, "GateEnv")
	add(d.Index == nil, "Index")
	add(d.Favicon == nil, "Favicon")
	add(d.Stat == nil, "Stat")
	if len(missing) > 0 {
		panic("webstatic: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 GateEnv 闸门判定失效、缺 Index 就没有首页字节（`/` 会白屏）、" +
			"缺 Favicon 任务栏/窗口图标就是 Chromium 的默认空白页图标、" +
			"缺 Stat 连副本在不在都判不出来 —— 全是假结论）")
	}
	return d
}

// System 生产装配：读 `go:embed` 的那两份副本，并在**装配期**就确认它们真的在。
//
// 副本不在 = 编译进去的东西坏了（或有人删了 `static/index.html` 却没重跑 regen）——
// 那属于**构建缺陷**，必须当场响亮，而不是等到用户打开界面看到白屏 / 看到默认图标。
func System(opts SystemOptions) Deps {
	index := opts.Index
	if index == nil {
		index = embeddedIndex
	}
	favicon := opts.Favicon
	if favicon == nil {
		favicon = embeddedFavicon
	}
	stat := opts.Stat
	if stat == nil {
		stat = embeddedStat
	}
	deps := Deps{GateEnv: opts.GateEnv, Index: index, Favicon: favicon, Stat: stat}.Require()
	if dirOK, fileOK := deps.Stat(); !dirOK || !fileOK {
		panic("webstatic: `go:embed` 副本不在（" + EmbeddedRelDir + "/" + IndexFileName +
			"）—— 跑 `bash _scratch/inner.sh regen webstatic --out-dir <repo>/testdata/golden/webstatic` 重新拷一份")
	}
	if data, err := deps.Favicon(); err != nil || len(data) == 0 {
		panic("webstatic: `go:embed` 的图标不在或读不出来（" + EmbeddedRelDir + "/" + FaviconFileName +
			"）—— 它由 `assets/deployfix.ico` 拷来，见 `favicon_test.go` 的 drift 守卫")
	}
	return deps
}

// ── 生产原语（**只有 embed 读**）────────────────────────────────────────────

// embeddedIndex 读 `go:embed` 的那份字节（**不碰这台机器的任何路径**）。
func embeddedIndex() ([]byte, error) {
	return fs.ReadFile(staticFiles, StaticDirName+"/"+IndexFileName)
}

// embeddedFavicon 读 `go:embed` 的图标字节。
func embeddedFavicon() ([]byte, error) {
	return fs.ReadFile(staticFiles, StaticDirName+"/"+FaviconFileName)
}

// embeddedStat 静态资源的"在不在"（参考实现的 `STATIC_DIR.is_dir()` +
// `(STATIC_DIR / "index.html").is_file()`）。
func embeddedStat() (bool, bool) {
	dir, err := fs.Stat(staticFiles, StaticDirName)
	dirOK := err == nil && dir.IsDir()
	info, err := fs.Stat(staticFiles, StaticDirName+"/"+IndexFileName)
	return dirOK, err == nil && info != nil && !info.IsDir()
}

// ── 服务面 ──────────────────────────────────────────────────────────────────

// ServeIndex 复刻 `@app.get("/")` → `FileResponse(STATIC_DIR / "index.html",
// headers={"Cache-Control": "no-store"})`。
//
// **只在方法已经是 GET 时调用**（方法判定在 `Handler`；HEAD 也走 405）。
//
// 走 `http.ServeContent` 而不是手写 `w.Write`：它给出的 `Content-Length` /
// `Accept-Ranges: bytes` / Range 支持与 Starlette 的 `FileResponse` 同一档。
// **零 modtime** ⇒ 不发 `Last-Modified`；也**不发 `ETag`** —— 这两处是**有意差异**
// （参考实现从盘上那份文件的 stat 派生，而 `go:embed` 的字节没有 mtime），
// 由真机验收逐头核对，见 `_scratch/round_p3_8/docs_section.md` ④。
func (d Deps) ServeIndex(w http.ResponseWriter, r *http.Request) {
	data, err := d.Index()
	if err != nil {
		missingIndex(w, err)
		return
	}
	w.Header().Set("Cache-Control", IndexCacheControl)
	w.Header().Set("Content-Type", IndexContentType)
	http.ServeContent(w, r, IndexFileName, time.Time{}, bytes.NewReader(data))
}

// MethodNotAllowed 复刻 Starlette 的 405：`Allow: GET` + `{"detail":"Method Not Allowed"}`。
//
// 逐字节对齐（金标 `index_head` / `index_post` / `index_put` / `index_delete` 冻着）：
// `Content-Type: application/json`（**不带 charset**）、体 31 字节。
// HEAD 会走这一支：`net/http` 的服务器对 HEAD **丢掉响应体但保留 `Content-Length`**，
// 与实测到的参考实现（`content-length: 31`、体空）一致。
func (d Deps) MethodNotAllowed(w http.ResponseWriter) {
	w.Header().Set("Allow", IndexRouteMethod)
	w.Header().Set("Content-Type", ContentTypeJSON)
	w.WriteHeader(http.StatusMethodNotAllowed)
	_, _ = w.Write([]byte(MethodNotAllowedBody))
}

// ServeFavicon 把嵌入的 `.ico` 发出去（浏览器**自动**会问 `/favicon.ico`）。
//
// `Cache-Control: no-store`：与首页同一条口径（升级后换图标时不会被旧缓存粘住；这个体只有
// 30 KB，重取一次的成本可以忽略）。
func (d Deps) ServeFavicon(w http.ResponseWriter, r *http.Request) {
	data, err := d.Favicon()
	if err != nil || len(data) == 0 {
		missingFavicon(w, err)
		return
	}
	w.Header().Set("Cache-Control", IndexCacheControl)
	w.Header().Set("Content-Type", FaviconContentType)
	http.ServeContent(w, r, FaviconFileName, time.Time{}, bytes.NewReader(data))
}

// Handler 把 `/`（与图标那条 Go 侧新增的路由）交给本层，**其余请求原样转给 next**。
//
// 判据（前三条都是实测冻下来的）：
//
//   - `r.URL.Path == "/"` 且方法 GET → 首页（200）；
//   - `r.URL.Path == "/"` 且方法不是 GET（**含 HEAD**）→ 405 + `Allow: GET`；
//   - `/favicon.ico` 且方法 GET → 图标（200 `image/x-icon`）；方法不是 GET → 405（同一条口径：
//     这条路由存在，只是不认别的方法 —— 而不是"路径不存在"的 404）；
//   - 其它路径（`/nope`、`/static/index.html`、`/index.html`、`/assets/app.js` …）→ `next`。
//     参考实现对这些一律 404「Not Found」，而那个形状属于 `internal/httpapi` 的 `notFound`
//     （FastAPI 的 `{"detail":"Not Found"}`）—— 本层**不复制**它，直接透传。
//
// `next` 必须是真 next（nil 会当场 panic，响亮）：本层只接管两条路径，
// 剩下的整个 HTTP 面都归它。
func (d Deps) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case IndexPath:
			if r.Method != IndexRouteMethod {
				d.MethodNotAllowed(w)
				return
			}
			d.ServeIndex(w, r)
			return
		case FaviconPath:
			if r.Method != IndexRouteMethod {
				d.MethodNotAllowed(w)
				return
			}
			d.ServeFavicon(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// IndexBytes 返回**嵌入的**首页字节（金标重放 / 真机验收 / 副本自检共用它）。
func (d Deps) IndexBytes() ([]byte, error) { return d.Index() }

// FaviconBytes 返回**嵌入的**图标字节（drift 守卫与真机验收共用它）。
func (d Deps) FaviconBytes() ([]byte, error) { return d.Favicon() }

// missingIndex 只在"编译进去的那份副本读不出来"时出现 —— 生产上 `System()` 已经拦住了，
// 所以这条是**结构性不可达**的兜底；真出现就响亮报 500，绝不静默回 404 或者空体
// （§10.4 第 75 条：未迁移 / 失败要响亮，不要静默降级）。
func missingIndex(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", ContentTypeJSON)
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = fmt.Fprint(w, pyjson.CanonicalString(pyjson.NewObjectFrom(
		pyjson.F("detail", "UI 静态文件读不出来："+err.Error()))))
}

// missingFavicon 同上的图标那一档（不打 404：那会让浏览器以为"没有图标"，静默回默认图标）。
func missingFavicon(w http.ResponseWriter, err error) {
	reason := "图标读不出来"
	if err != nil {
		reason += "：" + err.Error()
	}
	w.Header().Set("Content-Type", ContentTypeJSON)
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = fmt.Fprint(w, pyjson.CanonicalString(pyjson.NewObjectFrom(
		pyjson.F("detail", "UI 图标读不出来："+reason))))
}
