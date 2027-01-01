package clientshell

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/engine"
)

// SplashStarter 起一个加载页宿主（`ShellOptions.Splash`；nil = 不做加载页，走老路）。
type SplashStarter func(title string) (SplashHost, error)

// SplashHost 是加载页宿主的最小面（四个动作 + 一个等待）。
type SplashHost interface {
	// URL 加载页地址（窗口直接开它）。
	URL() string
	// Ready 引擎就绪：给出界面地址，页面会自己跳过去（302）。
	Ready(appURL string)
	// Failed 没起来：给出人话原因，页面显示"没能启动成功"那一块。
	Failed(reason string)
	// FailedAtPort 与 Failed 相同，并带上尝试过的引擎端口。
	FailedAtPort(reason string, port int)
	Wait(timeout float64) bool
	// Close 收摊（关监听；页面已经跳走之后调）。
	Close()
}

const splashPollMSText = "250"

const (
	AppWindowWidth  = 1280
	AppWindowHeight = 720
)

func AppWindowSizeFlag() string {
	return "--window-size=" + itoa(AppWindowWidth) + "," + itoa(AppWindowHeight)
}

func splashResizeScript() string {
	size := itoa(AppWindowWidth) + ", " + itoa(AppWindowHeight)
	return `<script>
(function () {
  function fit() { try { window.resizeTo(` + size + `); } catch (e) { /* 浏览器不给就算了 */ } }
  fit();
  setTimeout(fit, 500);
})();
</script>`
}

// itoa 是本层要的最小整数转文本（不引 strconv：这一层只要 0–9999 这一档）。
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}

const splashFaviconLink = `<link rel="icon" href="data:image/svg+xml,` +
	`%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E` +
	`%3Crect width='32' height='32' rx='7.2' fill='%230b0d0f'/%3E` +
	`%3Cpath d='M15.74 15.04C15.65 10.59 12.44 8.47 6.56 9.60C8.40 15.30 11.80 17.09 15.74 15.04Z' ` +
	`fill='%232ba078'/%3E` +
	`%3Cpath d='M16.00 20.00Q15.04 16.16 16.19 12.64' stroke='%2352c295' stroke-width='1.79' ` +
	`fill='none' stroke-linecap='round'/%3E` +
	`%3Cpath d='M16.00 14.56C20.75 16.17 24.34 13.57 25.60 6.88C18.80 6.64 15.47 9.57 16.00 14.56Z' ` +
	`fill='%237ae2b4'/%3E` +
	`%3Crect x='11.52' y='20.80' width='8.96' height='4.86' rx='0.88' fill='%23cfd5d7'/%3E` +
	`%3Crect x='9.98' y='19.39' width='12.03' height='2.11' rx='0.38' fill='%23f3f4f5'/%3E%3C/svg%3E">`

func SplashPage() string {
	const script = `<script>
(function () {
  function poll() {
    fetch("/state", { cache: "no-store" }).then(function (response) {
      return response.json();
    }).then(function (state) {
      if (state && state.ready) { window.location.replace("/go"); return; }
      if (state && state.failed) {
        if (window.__df_fail) { window.__df_fail(state.failed); }
        return;
      }
      setTimeout(poll, ` + splashPollMSText + `);
    }).catch(function () { setTimeout(poll, 500); });
  }
  poll();
})();
</script>`
	page := SplashHTML
	if index := strings.Index(page, "</head>"); index >= 0 {
		page = page[:index] + splashFaviconLink + splashResizeScript() + page[index:]
	}
	if index := strings.LastIndex(page, "</body>"); index >= 0 {
		return page[:index] + script + page[index:]
	}
	return page + script
}

// systemSplashHost 是生产实现（只绑 127.0.0.1:0 的临时页面服务）。
type systemSplashHost struct {
	server     *http.Server
	base       string
	done       chan struct{}
	closeDone  sync.Once
	closeSrv   sync.Once
	mu         sync.Mutex
	appURL     string
	failed     string
	enginePort int
}

func SystemSplashStarter(getenv func(string) string) SplashStarter {
	return func(title string) (SplashHost, error) {
		if GateClosedNetwork(getenv) {
			return nil, ErrNetworkGateClosed
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		networkCalls.Add(1)
		host := &systemSplashHost{
			base: "http://" + listener.Addr().String(), done: make(chan struct{}),
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/", host.handlePage)
		mux.HandleFunc("/state", host.handleState)
		mux.HandleFunc("/go", host.handleGo)
		host.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		go func() { _ = host.server.Serve(listener) }()
		return host, nil
	}
}

func (h *systemSplashHost) URL() string { return h.base + "/" }

func (h *systemSplashHost) Ready(appURL string) {
	h.mu.Lock()
	h.appURL = appURL
	h.mu.Unlock()
}

func (h *systemSplashHost) Failed(reason string) {
	h.mu.Lock()
	h.failed = reason
	h.mu.Unlock()
}

func (h *systemSplashHost) FailedAtPort(reason string, port int) {
	h.mu.Lock()
	h.failed = reason
	h.enginePort = port
	h.mu.Unlock()
}

func (h *systemSplashHost) Wait(timeout float64) bool {
	if timeout <= 0 {
		return false
	}
	select {
	case <-h.done:
		return true
	case <-time.After(time.Duration(timeout * float64(time.Second))):
		return false
	}
}

func (h *systemSplashHost) Close() {
	h.closeSrv.Do(func() { _ = h.server.Close() })
}

func (h *systemSplashHost) handlePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, SplashPage())
}

func (h *systemSplashHost) handleState(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	payload := map[string]any{"ready": h.appURL != "", "failed": h.failed}
	if h.failed != "" && h.appURL == "" {
		if reservation, reserved := engine.ReservedPort(h.enginePort); reserved {
			payload["reason"] = "reserved-port"
			payload["port"] = h.enginePort
			payload["port_start"] = reservation.Start
			payload["port_end"] = reservation.End
		}
	}
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(payload)
}

func (h *systemSplashHost) handleGo(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	target := h.appURL
	failed := h.failed
	h.mu.Unlock()
	if target == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		if failed != "" {
			_, _ = io.WriteString(w, "还没就绪："+failed)
			return
		}
		_, _ = io.WriteString(w, "还没就绪")
		return
	}
	h.closeDone.Do(func() { close(h.done) })
	http.Redirect(w, r, target, http.StatusFound)
}
