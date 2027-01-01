package webstatic

import "deployfix/src/internal/pyjson"

const (
	StaticDirName = "static"
	IndexFileName = "index.html"
	// IndexContentType `FileResponse` 对 `.html` 猜出来的 Content-Type。
	IndexContentType  = "text/html; charset=utf-8"
	IndexCacheControl = "no-store"
	IndexPath         = "/"
	IndexRouteMethod  = "GET"
	ContentTypeJSON   = "application/json"
	// MethodNotAllowedBody 405 的响应体（逐字节照抄 FastAPI 的 `{"detail":"Method Not Allowed"}`）。
	MethodNotAllowedBody = `{"detail":"Method Not Allowed"}`

	// EmbeddedRelDir `go:embed` 副本在仓库里的相对目录（regen 的资源落点）。
	EmbeddedRelDir     = "internal/webstatic/static"
	SourceRelativePath = "internal/webstatic/static/index.html"

	FaviconFileName = "favicon.ico"
	FaviconPath     = "/favicon.ico"
	// FaviconContentType `.ico` 的标准 Content-Type。
	FaviconContentType = "image/x-icon"

	TextLimit = 400

	// UIVersionPlaceholder 首页里等待构建版本注入的占位符。
	// 构建不会改写它：服务端在 / 返回首页时用 main.version 替换。
	UIVersionPlaceholder = "__UI_VERSION_PLACEHOLDER__"
)

const (
	// IndexBytes 首页字节数（`internal/webstatic/static/index.html`）。
	IndexBytes  = 452896
	IndexSHA256 = "2aebbc9f75364e52451182ef03753fbf91ac0437df089745012e5accf58f0285"
)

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
		pyjson.F("MOUNTS", []any{}),
		pyjson.F("TEXT_LIMIT", TextLimit),
	)
}
