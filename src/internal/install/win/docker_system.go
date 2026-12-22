package win

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"deployfix/src/internal/proc"
)

// `docker_setup` 那一族的**生产原语**（`_run` / `urllib.request.urlretrieve` / `subprocess.Popen`）。
//
// 与 `system.go` 的分工：`system.go` 是 `Deps` 的生产装配（模块级名字那一半），
// 这里放的是**只在 docker 族用到的两个原语**（出网下载 / 起 GUI 进程）与它们的闸门。
//
// # `_run` 在哪
//
// 参考实现的 `_run` 是"默认 runner"，它对位到 `Deps.Run`（`system.go` 的 `gatedRun`，
// 挂子进程闸门）+ `dockerRunnerOf` 那一层的三档折叠（`-1/-2/-3`）。
// **不在这里再写一份** —— 重写一份就是判据分叉（`D4` 族 / `go-lessons.md` 第 138 条）。

// dockerDownloadTimeout 是本层出网原语的超时。
//
// 参考实现 `urllib.request.urlretrieve` **没有超时**（默认 socket 超时是 None），
// Docker Desktop 安装器约 500MB ⇒ 这里给一个宽松的上限（1 小时）：有上限总比"永远挂着"好，
// 而"更快失败"会在大文件上误杀。这是**有意差异**（登记在 `docs_section.md` 的差异表里）。
const dockerDownloadTimeout = time.Hour

// dockerDownloader 取下载原语（`opts.Downloader` 优先，否则生产实现）。
func dockerDownloader(deps Deps, opts DockerOptions) func(url string, target string) error {
	if opts.Downloader != nil {
		return opts.Downloader
	}
	return SystemDockerDownload(deps.GateEnv)
}

// dockerLauncher 取启动原语（`opts.Launcher` 优先，否则生产实现）。
func dockerLauncher(deps Deps, opts DockerOptions) func(exe string) error {
	if opts.Launcher != nil {
		return opts.Launcher
	}
	return systemDockerLaunch(deps.GateEnv)
}

// SystemDockerDownload 是**真出网**原语：HTTP GET → 落盘。
//
// 闸门（**挂在原语上**，不是挂在业务分支上，§10.4 第 108 条）：
//
//	① 出网闸门 `DEPLOYFIX_WININSTALL_ALLOW_NETWORK` —— 关着时**连 DNS 都不查**；
//	② 写盘闸门 `DEPLOYFIX_INSTALL_ALLOW_WRITE`（与父层同一道）—— 关着时一个字节都不落。
//
// 关着时哨兵恒 0（`NetCalls()` / `WriteCalls()`），这是"闸门真的挂在原语上"的机械证据。
//
// **导出**（而不是留在包内）的理由：单测与真机验收（`acceptance/53`）都要**直接**判
// "闸门关着时零落痕 / 开着时真下载"—— 那是这一族唯一一处"进程内连外网"的原语，
// 判据必须能落到它身上（`go-lessons.md` 第 218 条：判据住在另一个执行面 = 看不见）。
func SystemDockerDownload(getenv func(string) string) func(url string, target string) error {
	return func(url string, target string) error {
		if GateClosedNet(getenv) {
			return ErrNetGateClosed
		}
		if GateClosedWrite(getenv) {
			return ErrWriteGateClosed
		}
		netCalls.Add(1)
		client := &http.Client{Timeout: dockerDownloadTimeout}
		response, err := client.Get(url) //nolint:noctx // 与参考实现的 urlretrieve 同形（无 ctx 可传）
		if err != nil {
			return err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return &dockerHTTPError{Status: response.StatusCode, URL: url}
		}
		payload, err := io.ReadAll(response.Body)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(toHostPath(target)), 0o755); err != nil {
			return err
		}
		writeCalls.Add(1)
		return os.WriteFile(toHostPath(target), payload, 0o644)
	}
}

// dockerHTTPError 是"下载到了但对方回了非 2xx"。
//
// 参考实现走 `urllib.request.urlretrieve`：非 2xx 会抛 `HTTPError`（`URLError` 的子类），
// 被 `install_docker` 的 `except Exception` 折成 `action="failed"`。Go 侧给一个**专门的类型**
// 是为了让"下载失败"那一格的 `type(exc).__name__` 对位得起来（父层的 `ErrorType` 拿到的
// 是这个类型名），而不是让调用方去猜 `err.Error()` 的文本。
type dockerHTTPError struct {
	Status int
	URL    string
}

func (e *dockerHTTPError) Error() string {
	return "HTTP " + strconv.Itoa(e.Status) + ": " + e.URL
}

// systemDockerLaunch 是**起 GUI 进程**的生产原语（Docker Desktop）。
//
// 走 `internal/proc.Start`（**全树唯一的子进程入口**，`TestNoBareExecOutsideProcPackage`
// 扫全树；本包自己的源码守卫也把 `os/exec` 列为禁区）。`ShowWindow: true` 是**故意的**：
// Docker Desktop 是 GUI 程序，套上 `CREATE_NO_WINDOW` 会把它的窗口藏掉。
//
// 闸门：子进程闸门 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（与 intake / 各层**逐字节同名** ——
// 起进程这件事只有一种机器状态）。
//
// **登记在案（一处与参考实现无关的差异）**：`proc.Start` 在 POSIX 上带 `Setsid`
// （`Popen` 的 `start_new_session=True` 口径），而参考实现这里是 `Popen([exe], close_fds=True)`
// **没有**新会话。这条只在 Linux 上看得见，而这一支（Docker Desktop 的启动）在 Windows 上
// 原生跑 —— 差异不可观测，登记在 `docs_section.md` 的差异表里。
func systemDockerLaunch(getenv func(string) string) func(exe string) error {
	return func(exe string) error {
		if GateClosedSubprocess(getenv) {
			return ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		_, err := proc.Start([]string{exe}, proc.Options{ShowWindow: true}, io.Discard)
		return err
	}
}
