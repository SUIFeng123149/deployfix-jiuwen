package panel

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed web/panel.html web/panel.css web/panel.js
var webFiles embed.FS

// Assets is the embedded read-only frontend shipped with the server.
func Assets() fs.FS {
	sub, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic("panel embedded assets: " + err.Error())
	}
	return sub
}

func servePanel(mux *http.ServeMux, assets fs.FS) {
	panel, err := fs.ReadFile(assets, "panel.html")
	if err != nil {
		panic("panel embedded page: " + err.Error())
	}
	page := func(w http.ResponseWriter, r *http.Request) {
		serveGet(w, r, "text/html; charset=utf-8", panel)
	}
	mux.HandleFunc("/", page)
	mux.HandleFunc("/panel.html", page)
	mux.Handle("/assets/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "面板是只读的：只接受 GET", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/assets/")
		switch path.Ext(name) {
		case ".css":
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
		case ".js":
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		default:
			http.NotFound(w, r)
			return
		}
		body, err := fs.ReadFile(assets, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(body)
	}))
}

func serveGet(w http.ResponseWriter, r *http.Request, contentType string, body []byte) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "面板是只读的：只接受 GET", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path != "/" && r.URL.Path != "/panel.html" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(body)
}
