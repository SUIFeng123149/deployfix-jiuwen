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

// SystemOptions 是生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv    func(string) string
	HTTPClient *http.Client
}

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

func newHTTPClient() *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: nil}}
}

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

func osExecutable() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
}

func osArgv0() string {
	if len(os.Args) == 0 {
		return ""
	}
	return os.Args[0]
}

func ExecutablePath() string { return osExecutable() }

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

func lookupInstallRootInputs(inputs []string, environ func(string) string) []string {
	out := []string{}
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
