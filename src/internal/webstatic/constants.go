package webstatic

import "deployfix/src/internal/pyjson"

// ── 常量表（用户可见口径的单一出口）──────────────────────────────────────────
//
// 参考实现：`web/app.py` 的
//
//	STATIC_DIR = Path(__file__).parent / "static"
//
//	@app.get("/")
//	def index():
//	    return FileResponse(STATIC_DIR / "index.html", headers={"Cache-Control": "no-store"})
//
// 金标 `constants` 用例把下面这些逐条冻住（**少一个就是一个漂移入口**）：
// 目录名 / 文件名 / Content-Type / Cache-Control / **字节数 + sha256** /
// **`/` 是唯一一条静态路由且只有 GET** / **没有任何 `Mount`**。
const (
	// StaticDirName 参考实现 `STATIC_DIR.name`（也是 `go:embed` 那一层子目录名）。
	StaticDirName = "static"
	// IndexFileName 首页文件名（参考实现里 `STATIC_DIR / "index.html"`）。
	IndexFileName = "index.html"
	// IndexContentType `FileResponse` 对 `.html` 猜出来的 Content-Type。
	IndexContentType = "text/html; charset=utf-8"
	// IndexCacheControl 参考实现显式给的那一句 `Cache-Control`（**唯一的缓存策略**）。
	IndexCacheControl = "no-store"
	// IndexPath 静态路由路径 —— 参考实现里**只有这一条**（没有 `StaticFiles` mount，
	// 所以 `/static/index.html` 与 `/index.html` 都是 404，哪怕它们真的存在）。
	IndexPath = "/"
	// IndexRouteMethod 静态路由**唯一**认得的方法。**HEAD 不在里面**（实测：405）——
	// Starlette 这一版不给 `GET` 路由自动加 HEAD，而 Go 的 `ServeMux` 的 `GET` 模式**会**
	// 匹配 HEAD ⇒ 本层必须自己判方法，不许把这件事交给 mux。
	IndexRouteMethod = "GET"
	// ContentTypeJSON FastAPI 的 JSON 响应头（**不带 charset**）。
	ContentTypeJSON = "application/json"
	// MethodNotAllowedBody 405 的响应体（逐字节照抄 FastAPI 的 `{"detail":"Method Not Allowed"}`）。
	MethodNotAllowedBody = `{"detail":"Method Not Allowed"}`

	// EmbeddedRelDir `go:embed` 副本在仓库里的相对目录（regen 的资源落点）。
	EmbeddedRelDir = "internal/webstatic/static"
	// SourceRelativePath 界面源的相对路径 —— **就是本包 `go:embed` 的那一份**。
	//
	// ⚠ 这一格在 2026-09-24（v0.56.56）**换过锚**：Go 版彻底独立之后，界面的单一事实来源
	// 是 `internal/webstatic/static/index.html`（本产品的界面），不再是 Python 备份里的
	// `src/deployfix/web/static/index.html`（那一份冻在 v0.56.55，只作历史留档）。
	// 换锚的连带改动（同一次提交）：① `testdata/golden/webstatic/regen.py` 不再从 Python
	// 那边**拷副本**、也不再把它放进 `artifacts()`；② `constants` 用例里的
	// `INDEX_BYTES` / `INDEX_SHA256` **改由 regen 从本文件算**（于是 `--check` 仍然自洽，
	// 而**页面身份依旧被金标钉着** —— 只是来源换成了 Go 侧唯一源）；③ HTML 响应体记录里的
	// `bytes` / `sha256` / `content_length`（webstatic 与 http 两域）**不再记**：页面随时会改，
	// 那份判据由 `IndexBytes` / `IndexSHA256` + 真机 `acceptance/38` ④.7/④.8 承担
	// （见 `handoff/DECISIONS.md` **D66**）。
	SourceRelativePath = "internal/webstatic/static/index.html"

	// ── 下面三个是**Go 侧新增的那一条路由**（参考实现里没有）────────────────────
	//
	// 为什么加（第十九条轨道，用户 2026-09-23 报「任务栏与窗口上显示的图标还是黑色框的文件图标」）：
	// D45 定的窗口档是 **Edge 应用模式**（`msedge --app=<url>`）——**实测**（真机取窗口图标：
	// `WM_GETICON` 把窗口图标取回来存 PNG）证明：那种窗口的任务栏/标题栏图标取的是
	// **页面的 favicon**，而不是 `msedge.exe` 的图标。参考实现那会儿界面跑在 **pywebview**
	// （原生窗，图标来自 exe），所以它**没有** favicon 路由也不缺什么；换成 Edge 应用窗口之后，
	// 没有 favicon 就只能是 Chromium 的默认"空白页"图标 —— 那正是用户看到的那个形状。
	//
	// ⚠ 这三个**不进 `Constants()`**：那张表要逐字节对齐参考实现（金标 `constants` 用例），
	// 塞进 Go 独有的东西会让它当场红。它们的判据在 `favicon_test.go`（含"与
	// `assets/deployfix.ico` 逐字节相同"的 drift 守卫）。
	FaviconFileName = "favicon.ico"
	// FaviconPath 浏览器**自动**会问的那条路径（页面里不写 `<link rel="icon">` 也会问它 ——
	// 首页那份字节是**我们自己的界面源**（v0.56.56 起），但那条路由是 Go 侧独有的，
	// 页面里加不加 `<link rel="icon">` 都不影响这条判据）。
	FaviconPath = "/favicon.ico"
	// FaviconContentType `.ico` 的标准 Content-Type。
	FaviconContentType = "image/x-icon"

	// TextLimit 短响应体进金标**原文**的上限（与 `testdata/golden/webstatic/regen.py`
	// 的 `TEXT_LIMIT` 同一个口径；首页那种长响应体自 v0.56.56 起**只进常量表的两个数**，
	// 不在 `record_of` 里记 `bytes`/`sha256` —— 见 D66）。
	TextLimit = 400
)

// 首页副本的两个"防漂移"常量：**写死在源码里**，由
// `TestEmbeddedIndexMatchesConstants`（重算 `go:embed` 的字节）与
// `testdata/golden/webstatic/expected.json` 的 `constants` 用例**两侧同时**断言。
//
// 为什么写死而不是运行时算：写死的那一份能被"副本被改了一个字节"打红（这是本轮要的判据）；
// 运行时算出来的 sha256 永远"自洽"，漂移了也看不出来。
//
// **这一对是页面身份的落点**（v0.56.56 换锚之后的唯一写面）：改了界面就跑
// `python _scratch/ui_pin.py <新版本>` 把它俩重算，再跑
// `bash _scratch/inner.sh regen webstatic --out-dir <repo>/testdata/golden/webstatic`
// 让 `expected.json` 的 `constants` 用例跟上（regen 现在是**从本文件**读页面字节的）。
const (
	// IndexBytes 首页字节数（`internal/webstatic/static/index.html`）。
	IndexBytes = 422726
	// IndexSHA256 首页 sha256（与金标 `constants` 用例、`http` 域那条 `/` 的判据**同一个值**）。
	IndexSHA256 = "37d67544b37ffc6c0b9e1c425f4ff7df717ffe59a8f9980c52ad9ff2e3886cdb"
)

// Constants 返回这一层的常量表（保序对象；键序由 `pyjson.NewObjectFrom` 固定）。
//
// 它是金标 `webstatic` 域 `constants` 用例的 Go 侧对位 —— 测试与真机验收都调**这一份**，
// 不许自己另造一张表（那样测的是"测试自己的表"，生产改错了也照样绿）。
func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("STATIC_DIR_NAME", StaticDirName),
		pyjson.F("INDEX_FILE_NAME", IndexFileName),
		pyjson.F("INDEX_CONTENT_TYPE", IndexContentType),
		pyjson.F("INDEX_CACHE_CONTROL", IndexCacheControl),
		pyjson.F("INDEX_BYTES", IndexBytes),
		pyjson.F("INDEX_SHA256", IndexSHA256),
		pyjson.F("RESOURCES", []any{IndexFileName}),
		pyjson.F("SOURCE_RELATIVE_PATH", SourceRelativePath),
		pyjson.F("EMBED_RELATIVE_DIR", EmbeddedRelDir),
		pyjson.F("INDEX_ROUTE_PATH", IndexPath),
		pyjson.F("INDEX_ROUTE_METHODS", []any{IndexRouteMethod}),
		// 参考实现里**没有** `Mount`（`app.routes` 里数出来的）—— `/static/*` 404 的根因。
		pyjson.F("MOUNTS", []any{}),
		pyjson.F("TEXT_LIMIT", TextLimit),
	)
}
