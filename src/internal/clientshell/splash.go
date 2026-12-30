package clientshell

// 加载页宿主（第十九条轨道）：把"引擎还没起来"这段等待变成**看得见的页面**。
//
// # 为什么要有它（用户 2026-09-23 报的「现在双击启动应用的加载页面也没了」）
//
// 参考实现 `client.py::_run_windowed`（v0.56.4）是"**先出窗口、引擎在后台起**"：窗口一开
// 就先渲染 `_SPLASH_HTML`（"正在启动…引擎就绪后自动进入界面"），引擎就绪后那个窗口自己换页。
// 第十五条轨道把第 ① 档窗口换成 **Edge 应用模式**（D45）之后，`WindowOpener` 变成非 nil
// ⇒ `Shell.Run` 走的是"**先起引擎、就绪了才开窗**"那条老路：双击之后屏幕上**什么都没有**，
// 几秒钟后界面才突然出现 —— 加载页就是这么没的。
//
// # 形态（为什么是本机临时 HTTP 服务，而不是本地 HTML 文件）
//
// 加载页要在**引擎起来之前**就画出来，而此时：
//
//   - 引擎的端口还没定、`token` 也还没生成 ⇒ **界地址事先不知道**，页面拿不到要跳去的 URL；
//   - `file://` 页面里的 `fetch` 被浏览器按"跨源 + 不透明源"掐掉 —— 探不到状态接口，
//     也就没法自己换页（靠 `<script>`/`<img>` 探测那类土办法还会撞 PNA / 混合内容策略）。
//
// 所以本层起一个**只绑 `127.0.0.1:0`**（随机端口、只服务本进程这一次启动）的小服务，
// 页面与它的状态接口**同源**：
//
//	GET /        加载页（冻结的 `SplashHTML` + 一段轮询脚本）
//	GET /state   {"ready": bool, "failed": "<原因>"} —— **不含令牌、不含界地址**
//	GET /go      引擎就绪 → 302 到界面地址；没就绪 → 409
//
// 令牌**只经 `/go` 的 302 交给浏览器**（`Location` 头），一个字节都不进 JSON、也不进页面脚本
// （与 D45 对向导服务那份口径同族：令牌不走页面的可读通道）。
//
// # 闸门
//
// 原语是"占一个本机回环端口 + 收发本机 HTTP"，与 `internal/engine` 探端口/连引擎**同一族**
// ⇒ 复用那道闸门 `DEPLOYFIX_ENGINE_ALLOW_NETWORK`（本包已声明同一常量 `EnvAllowNetwork`）。
// 关着时**进门第一步**就如实回错、一个监听都不起（`NetworkCalls()` 恒 0）—— 于是双击那条路
// 退回"先起引擎再开窗"的老行为（如实记一行），绝不静默什么都不做。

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
	// Wait 等页面真的跳走（或者超时）—— 返回是否已经跳走。
	Wait(timeout float64) bool
	// Close 收摊（关监听；页面已经跳走之后调）。
	Close()
}

// splashPollMSText 是注入脚本里的轮询间隔（毫秒）—— 与 `SplashPollS`（0.25s）同口径。
const splashPollMSText = "250"

// AppWindowWidth / AppWindowHeight 是客户端第 ① 档（Edge 应用模式）窗口的**默认尺寸**：
// 1280×720 = **16:9**（用户 2026-09-23 原话：「应用打开的默认比例应该是 16:9」）。
//
// # 为什么由**加载页**去调 `window.resizeTo`（而不是靠 `msedge --window-size=`）
//
// 一手实测（`_scratch/round_batch18/probe_*`，真机量 `GetWindowRect`）：
//
//   - `msedge --app=<url> --window-size=1280,720` 在"Edge 已经在跑"的机器上**不生效** ——
//     命令被转交给已有浏览器进程，量到的窗口是 `1010x1084`（Edge 自己的默认应用窗尺寸），
//     换 `--user-data-dir` 也一样（同一进程接手）；
//   - 而**应用窗口里**的 JS `window.resizeTo(1280,720)` **生效**：同一个页面里调一次，
//     窗口就变成正好 `1280x720`（实测），并且导航到界面之后**尺寸保持**（同一个窗口）。
//
// 所以：`--window-size` 仍然照发（在"Edge 没在跑"时能省掉一次可见的调整；它只是提示），
// **兜底与真正的保证是加载页这一句 `resizeTo`**。
//
// ⚠ 这两个数**不进 `Constants()`**（那张表逐字节对齐参考实现），判据在 `splash_test.go`。
const (
	AppWindowWidth  = 1280
	AppWindowHeight = 720
)

// AppWindowSizeFlag 是给 Edge 的那一个尺寸开关（`internal/cli` 的窗口档用它）。
//
// 单一事实来源：数字只写在上面的常量里，`--window-size=` 与加载页的 `resizeTo` 都从它派生
// （两处各写一遍 1280/720 迟早漂移）。
func AppWindowSizeFlag() string {
	return "--window-size=" + itoa(AppWindowWidth) + "," + itoa(AppWindowHeight)
}

// splashResizeScript 是加载页里那句"把窗口调成 16:9"（见 `AppWindowWidth` 的注释）。
//
// 调两次（立刻 + 0.5s）：窗口刚建出来时那次调用可能还没落定，**实测**两次都成功、且第二次
// 之后尺寸稳定（探针 `probe_resize_js.ps1` 连测 14 秒都是 `1280x720`）。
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

// splashFaviconLink 是加载页自己的图标（内联 SVG 的 data URI，**不依赖引擎**——引擎还没起来）。
//
// 为什么要有它（用户 2026-09-23）：「任务栏与窗口上显示的图标还是黑色框的文件图标」——
// D45 的 Edge 应用窗口，其任务栏/标题栏图标取自**页面 favicon**（真机 `WM_GETICON` 实测）。
// 加载页是引擎起来**之前**那一屏，此刻引擎的 `/favicon.ico` 还不存在 ⇒ 不给它一个图标，
// 用户在"正在启动…"那几秒里看到的仍是 Chromium 的默认空白页图标。
//
// 用内联 SVG 而不是拷一份 `assets/deployfix.ico` 进本包：`go:embed` 只能嵌**包目录之内**的
// 文件（`assets/` 在仓库根，嵌不进来），而引导一次的 30 KB 二进制不值得为它在本包留副本。
//
// 形状照抄 `scripts/make_icon.py` 的一份手抄件（2026-12-16 换成「回春发芽」：墨黑圆角底 +
// 两片叶 + 白花盆）—— 这里必须与那份图标同形，否则启动那几秒任务栏上是另一个 logo。
// 几何从 `make_icon.py` 的植被常量换算到 32×32（LEAF_BACK/LEAF_FRONT 的三次贝塞尔控制点、
// STEM_CTRL 的二次曲线、花盆的两个圆角矩形）；改那边的比例，这里要跟着改。
// 引擎就绪、页面跳到界面之后，图标会换成引擎真正发出的 `/favicon.ico`（同一份 `assets/deployfix.ico`）。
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

// SplashPage 是加载页正文：**冻结的 `SplashHTML` + 三处注入**（图标 + 窗口尺寸 + 轮询脚本）。
//
// 为什么都注入而不是改 `SplashHTML`：那个常量是金标契约（`Constants()` 逐字节冻着），
// 改它等于改用户可见文案。这里只是**在它里面**插几段本层自己的东西：`</head>` 前图标与
// "把窗口调成 16:9"那句、`</body>` 前轮询脚本 —— 其余字节一个字都不动
// （`TestSplashPageKeepsTheFrozenHTML` 钉着）。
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
	server    *http.Server
	base      string
	done      chan struct{}
	closeDone sync.Once
	closeSrv  sync.Once
	mu        sync.Mutex
	appURL    string
	failed    string
	enginePort int
}

// SystemSplashStarter 造生产宿主：**闸门关着时一个监听都不起**（回 `ErrNetworkGateClosed`）。
//
// 由上层（`internal/cli` 的窗口装配）交给 `ShellOptions.Splash` —— 本包不自己决定
// "这一次要不要加载页"（那是外壳的形状问题，不是原语问题）。
func SystemSplashStarter(getenv func(string) string) SplashStarter {
	return func(title string) (SplashHost, error) {
		if GateClosedNetwork(getenv) {
			return nil, ErrNetworkGateClosed
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		// 哨兵：真占了本机一个回环端口才算一次机器动作（闸门关着时上面已经 return ⇒ 恒 0）。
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
	// "页面跳走了"这件事**只有这里能观测到** ⇒ 它是 `Wait` 的信号源。
	h.closeDone.Do(func() { close(h.done) })
	http.Redirect(w, r, target, http.StatusFound)
}
