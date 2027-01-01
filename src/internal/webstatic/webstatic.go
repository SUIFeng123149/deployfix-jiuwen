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

func InjectionPointCount() int { return 4 }

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
	Index   func() ([]byte, error)
	Favicon func() ([]byte, error)
	Stat    func() (bool, bool)
	// Version 是服务端 /api/meta 暴露的同一份构建版本。首页里的
	// UIVersionPlaceholder 占位符会被替换成它，保证页面版本守卫永远与服务端一致。
	Version string
}

type Deps struct {
	GateEnv func(string) string
	Index   func() ([]byte, error)
	Favicon func() ([]byte, error)
	Stat    func() (bool, bool)
}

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

func System(opts SystemOptions) Deps {
	index := opts.Index
	if index == nil {
		version := opts.Version
		index = func() ([]byte, error) {
			data, err := embeddedIndex()
			if err != nil || version == "" {
				return data, err
			}
			return bytes.ReplaceAll(data, []byte(UIVersionPlaceholder), []byte(version)), nil
		}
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

func embeddedIndex() ([]byte, error) {
	return fs.ReadFile(staticFiles, StaticDirName+"/"+IndexFileName)
}

// embeddedFavicon 读 `go:embed` 的图标字节。
func embeddedFavicon() ([]byte, error) {
	return fs.ReadFile(staticFiles, StaticDirName+"/"+FaviconFileName)
}

func embeddedStat() (bool, bool) {
	dir, err := fs.Stat(staticFiles, StaticDirName)
	dirOK := err == nil && dir.IsDir()
	info, err := fs.Stat(staticFiles, StaticDirName+"/"+IndexFileName)
	return dirOK, err == nil && info != nil && !info.IsDir()
}

// ── 服务面 ──────────────────────────────────────────────────────────────────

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

func (d Deps) MethodNotAllowed(w http.ResponseWriter) {
	w.Header().Set("Allow", IndexRouteMethod)
	w.Header().Set("Content-Type", ContentTypeJSON)
	w.WriteHeader(http.StatusMethodNotAllowed)
	_, _ = w.Write([]byte(MethodNotAllowedBody))
}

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

func (d Deps) IndexBytes() ([]byte, error) { return d.Index() }

func (d Deps) FaviconBytes() ([]byte, error) { return d.Favicon() }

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
