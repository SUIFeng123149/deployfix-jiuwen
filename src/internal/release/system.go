package release

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/pyjson"
)

// 生产装配 —— 把 `Deps` 的 15 个注入点接上**真实现**（照 `internal/deps` /
// `internal/selfcheck` / `internal/verify` 的模式：装配集中在一处 + `Require()` 逐项点名 +
// 两个守卫单测）。
//
// **闸门挂在生产原语上**：
//
//	HTTPGet / HTTPDownload          DEPLOYFIX_RELEASE_ALLOW_NETWORK
//	FS 的**写面**                   DEPLOYFIX_RELEASE_ALLOW_WRITE
//	Run                             DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//
// 关着时原语自己也不许被绕过（第二道保险）：`HTTPGet`/`HTTPDownload` 回
// `ErrNetworkGateClosed`、写面回 `ErrWriteGateClosed`、`Run` 回 `ErrSubprocessGateClosed`。
// 业务层的"进门第一步"另有一道（`CheckUpdate` / `DownloadPackage` 里的 `GateClosedX` 判定），
// 保证用户看到的是"这一步没做"而不是"没查到更新"。
//
// 落痕哨兵 `ExternalCalls()` / `NetworkCalls()` / `WriteCalls()` 关着时恒 0。

// SystemOptions 是生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
	// HTTPClient 是出网用的客户端（nil → 一个**不信任环境代理**的默认客户端）。
	// 显式摆出来是为了让"代理 / 超时 / 重定向"这些策略一眼可查，也让验收能整条换掉。
	HTTPClient *http.Client
}

// System 是**生产用**的 `Deps`（16 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	client := opts.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	return Deps{
		FS:                 systemFS{getenv: getenv},
		HTTPGet:            gatedHTTPGet(getenv, client),
		HTTPDownload:       gatedHTTPDownload(getenv, client),
		Environ:            getenv,
		Time:               func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
		GMTime:             func() time.Time { return time.Now().UTC() },
		Strftime:           StrftimeC,
		Sleep:              func(seconds float64) { time.Sleep(time.Duration(seconds * float64(time.Second))) },
		PlatformKey:        func() string { return artifacts.PlatformKey("", "") },
		Executable:         func() string { return osExecutable() },
		Argv0:              func() string { return osArgv0() },
		DefaultInstallRoot: func() string { return DefaultInstallRoot(systemEnvironOnly{getenv: getenv}) },
		LookupInstallRoot:  lookupInstallRootInputs,
		Which:              systemWhich,
		ErrorType:          systemErrorType,
		Run:                systemRun(getenv),
		DpkgHasPackage: func(name string) bool {
			return dpkgHasPackagePrimitive(systemDpkgLookup{getenv: getenv}, name)
		},
		GateEnv: getenv,
	}.Require()
}

// newHTTPClient 造出网客户端。
//
// **三处刻意选择**（对应 `_http_get` / `_http_download` 的 `trust_env=False` /
// `follow_redirects=True`）：
//
//   - `Proxy = nil`：**不读环境代理**（shell 里那个指向未启动 Clash 的 `http_proxy`
//     正是本工作区反复踩的坑）；
//   - 默认的 `CheckRedirect` 就是"跟最多 10 次重定向"（`follow_redirects=True`）；
//   - 超时**逐次请求传**（`httpx.get(url, timeout=timeout)`），不在客户端上写死。
func newHTTPClient() *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: nil}}
}

// ── 网络原语（生产实现；**闸门挂在它身上**）────────────────────────────────

// gatedHTTPGet 生产"取清单"原语（`_http_get(url, timeout)`）。
func gatedHTTPGet(getenv func(string) string, client *http.Client) func(string, float64) (string, error) {
	return func(url string, timeoutSeconds float64) (string, error) {
		if GateClosedNetwork(getenv) {
			return "", ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		request, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return "", err
		}
		response, err := doWithTimeout(client, request, timeoutSeconds)
		if err != nil {
			return "", err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode >= 400 {
			return "", newRepoError("HTTP %d", response.StatusCode)
		}
		body, err := io.ReadAll(response.Body)
		if err != nil {
			return "", err
		}
		return string(body), nil
	}
}

// gatedHTTPDownload 生产"下载"原语（`_http_download(url, target, timeout)`：
// `httpx.stream("GET", ...)` 分块写盘）。
func gatedHTTPDownload(getenv func(string) string, client *http.Client) func(string, string, float64) error {
	return func(url string, target string, timeoutSeconds float64) error {
		if GateClosedNetwork(getenv) {
			return ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		request, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		response, err := doWithTimeout(client, request, timeoutSeconds)
		if err != nil {
			return err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode >= 400 {
			return newRepoError("HTTP %d", response.StatusCode)
		}
		handle, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(handle, response.Body); err != nil {
			_ = handle.Close()
			return err
		}
		return handle.Close()
	}
}

// doWithTimeout 复刻 `httpx.get(url, timeout=timeout)`：**超时逐次请求传**
// （不在客户端上写死 —— 同一份 Deps 会被不同调用方用不同超时复用）。
func doWithTimeout(client *http.Client, request *http.Request, timeoutSeconds float64) (*http.Response, error) {
	if timeoutSeconds <= 0 {
		return client.Do(request)
	}
	ctx, cancel := context.WithTimeout(request.Context(),
		time.Duration(timeoutSeconds*float64(time.Second)))
	response, err := client.Do(request.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	// 让调用方读完响应体之后自动取消（否则连接会一直挂着）。
	response.Body = &cancelOnClose{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}

// cancelOnClose 读完 / 关掉响应体之后取消上下文。
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

// ── 进程自身信息 ────────────────────────────────────────────────────────────

// osExecutable 复刻 `sys.executable`。
func osExecutable() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
}

// osArgv0 复刻 `sys.argv[0]`。
func osArgv0() string {
	if len(os.Args) == 0 {
		return ""
	}
	return os.Args[0]
}

// ExecutablePath 是给调用方（CLI / 验收）用的 `sys.executable`（**别名，不重造**）。
func ExecutablePath() string { return osExecutable() }

// PathsFor 是给验收用的"这一层会碰到的几个目录"（**只读，不写**）。
//
// 为什么要它：真机验收要能断言"闸门关着时一个字节都没落到这些地方"——
// 那些地方必须由**生产代码**算出来（不能由验收脚本自己拼，否则测的是脚本的假设）。
func PathsFor(config *pyjson.Object) map[string]string {
	root := DataRoot(config)
	return map[string]string{
		"data_root":     root,
		"state_path":    filepath.Join(root, StateName),
		"manifest":      filepath.Join(root, ManifestName),
		"manifest_name": ManifestName,
		"state_name":    StateName,
		"payload_dir":   DebPayloadDir,
	}
}

// systemDpkgLookup 是"生产实现那一半"的最小外壳：
// `_dpkg_has_package` 只用 `Which` 与 `Run` 两处原语，这里把它们接上真实现
// （两条都带闸门），免得为了一个函数把整个 `Deps` 再绕一圈。
type systemDpkgLookup struct {
	getenv func(string) string
}

func (s systemDpkgLookup) Which(name string) string { return systemWhich(name) }

func (s systemDpkgLookup) Run(argv []string, options RunOptions) (*RunResult, error) {
	return systemRun(s.getenv)(argv, options)
}

// lookupInstallRootInputs 是 `running_install_root()` 那三处"读机器"的生产实现：
// 把 `sys.executable` / `sys.argv[0]` / `DEPLOYFIX_ROOT` 三个候选做 `Path(...).resolve()`
// 之后返回（**去重、保序**；空串跳过 —— 与参考实现那句 `if not raw: continue` 一致）。
func lookupInstallRootInputs(inputs []string, environ func(string) string) []string {
	out := []string{}
	// **不去重**：参考实现是 `for raw in (sys.executable, sys.argv[0], environ.get(...))`
	// 逐个 `seen.extend(...)` —— 同一个路径写三次就展开三次（金标里的重复就是它）。
	for _, raw := range append(append([]string{}, inputs...), environ("DEPLOYFIX_ROOT")) {
		if raw == "" {
			continue
		}
		if resolved := absPath(raw); resolved != "" {
			out = append(out, resolved)
		}
	}
	return out
}

// systemEnvironOnly 是只实现 `Environ` 那一半的小外壳（`DefaultInstallRoot` 只用它）。
type systemEnvironOnly struct {
	getenv func(string) string
}

func (s systemEnvironOnly) Environ(name string) string { return s.getenv(name) }
