package panel

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// ServeOptions are intentionally explicit: no default fixture, no random data.
type ServeOptions struct {
	Listen string
	Events string
	Open   bool
}

// ParseServeArgs parses only the read-only panel server flags.
func ParseServeArgs(args []string) (ServeOptions, error) {
	eventCount := 0
	for _, argument := range args {
		if argument == "--events" || strings.HasPrefix(argument, "--events=") {
			eventCount++
		}
	}
	if eventCount > 1 {
		return ServeOptions{}, errors.New("--events 只能指定一次")
	}
	var options ServeOptions
	set := flag.NewFlagSet("deployfix-panel", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	// Port 0 keeps the demo startable when the documented default port is
	// reserved or another panel instance is already running.
	set.StringVar(&options.Listen, "listen", "127.0.0.1:0", "HTTP listen address")
	set.StringVar(&options.Events, "events", "", "recorded events JSONL/JSON path")
	set.BoolVar(&options.Open, "open", false, "open the panel in the default browser")
	if err := set.Parse(args); err != nil {
		return ServeOptions{}, err
	}
	if set.NArg() != 0 {
		return ServeOptions{}, fmt.Errorf("不接受位置参数: %s", strings.Join(set.Args(), " "))
	}
	if strings.TrimSpace(options.Events) == "-" {
		return ServeOptions{}, errors.New("不支持从 stdin 注入事件；请给出已落盘的结果文件")
	}
	return options, nil
}

// Serve starts the real panel and blocks until ctx is canceled or the server
// fails. It proves socket readiness before printing the usable URL.
func Serve(ctx context.Context, options ServeOptions, logs io.Writer) error {
	status := &SourceStatus{
		State:   "not_configured",
		Message: "未配置事件来源。使用 --events <真实结果文件> 后重启面板。",
	}
	var snapshot Snapshot
	if options.Events != "" {
		loaded, err := ReadEvents(options.Events)
		if err != nil {
			status = &SourceStatus{
				Configured: true,
				State:      "error",
				Message:    err.Error(),
				Path:       options.Events,
			}
		} else {
			snapshot = loaded
			status = &loaded.Status
		}
	}
	watcher := snapshot.WatchAppends(ctx)
	handler := NewHandler(snapshot.Events, status, Assets(), watcher)
	listener, err := net.Listen("tcp", options.Listen)
	if err != nil {
		return err
	}
	url := "http://" + listener.Addr().String() + "/"
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- server.Serve(listener)
	}()
	if status.State == "ready" {
		fmt.Fprintf(logs, "panel=READY url=%s source=%s events=%d\n",
			url, status.State, status.Loaded)
	} else {
		fmt.Fprintf(logs, "panel=LISTENING url=%s source=%s events=%d reason=%s\n",
			url, status.State, status.Loaded, status.Message)
	}
	if status.SHA256 != "" {
		fmt.Fprintf(logs, "panel_source=%s sha256=%s\n", status.Path, status.SHA256)
	}
	if options.Open {
		if err := openBrowser(url); err != nil {
			fmt.Fprintf(logs, "panel_open=SKIP error=%v url=%s\n", err, url)
		}
	}
	select {
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func openBrowser(url string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		command = exec.Command("open", url)
	default:
		command = exec.Command("xdg-open", url)
	}
	return command.Start()
}

func Usage() string {
	return `用法: go run ./cmd/deployfix-panel [--listen 127.0.0.1:0] [--events <result.json>] [--open]

只读面板只展示已有真实结果文件中的编排步骤；没有 --events 时页面如实显示来源未配置。
默认绑定临时端口并在启动日志里打印实际 URL。
服务只有 GET 路由，不接受查询参数或 stdin 事件注入。
`
}

func EnvListen() string {
	return strings.TrimSpace(os.Getenv("DEPLOYFIX_PANEL_LISTEN"))
}
