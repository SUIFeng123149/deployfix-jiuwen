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
		response, err := client.Get(url) //nolint:noctx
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

type dockerHTTPError struct {
	Status int
	URL    string
}

func (e *dockerHTTPError) Error() string {
	return "HTTP " + strconv.Itoa(e.Status) + ": " + e.URL
}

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
